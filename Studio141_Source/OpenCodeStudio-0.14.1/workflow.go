package main

import (
	"context"
	"errors"
	"net/http"
	"opencode-studio/internal/planexecute"
	sessionstore "opencode-studio/internal/session"
	"opencode-studio/internal/taskrouter"
	"opencode-studio/internal/taskstate"
	"time"
)

const (
	modeAsk  = "ask"
	modeRead = "read_only"
	modePlan = "plan"
	modeEdit = "workspace_edit"
	modeFull = "full_access"
)

func validMode(m string) bool {
	return m == modePlan || m == modeAsk || m == modeRead || m == modeEdit || m == modeFull
}
func effectiveMode(s *Session) string {
	if s != nil && validMode(s.PermissionMode) {
		return s.PermissionMode
	}
	return modeAsk
}
func policyPrompt(mode string) string {
	switch mode {
	case modePlan:
		return "Plan mode: investigate and present an actionable plan. Use todowrite to track planning steps when useful. Never edit project files or execute commands. Even if asked to implement, instruct the user to switch permission mode explicitly first."
	case modeRead:
		return "Read-only mode: inspect and explain; do not attempt writes or commands."
	case modeEdit:
		return "Workspace file tools are auto-approved; commands, network, browser, MCP and other resource actions still require approval."
	case modeFull:
		return "User explicitly enabled full access for this session. All available tools, including web search/fetch, weather, browser, MCP, shell, PTY, delegation and worktrees, are auto-approved within the current task. Do not ask the user for routine permission or use question as an approval substitute. Ask only for genuinely missing information or material decisions not delegated by the user. Commands are not sandboxed; network settings, resource validation and child isolation remain in force. Stay within the user's task and avoid destructive unrelated actions."
	default:
		return "Resource actions including writes, commands, network, browser and MCP require approval through the tool approval flow."
	}
}

type QueuedPrompt = sessionstore.QueuedPrompt
type TaskState struct {
	State           string `json:"state"`
	Pending         int    `json:"pending"`
	Queued          int    `json:"queued"`
	Background      int    `json:"background"`
	ResumeAvailable bool   `json:"resumeAvailable,omitempty"`
	ResumeReason    string `json:"resumeReason,omitempty"`
}

// All workflow mutations are called with c.mu held. Queue starts only after a successful turn or explicit resume.
func (c *Core) taskState(s *Session) TaskState {
	v := TaskState{State: s.LastState, Queued: len(s.Queue)}
	if v.State == "" {
		v.State = "idle"
	}
	if c.active[s.ID] != nil {
		v.State = "running"
	}
	v.Pending = len(c.permissions.List(s.ID))
	if c.jobs != nil {
		v.Background = c.jobs.CountActive(s.ID)
	}
	if v.Pending > 0 {
		v.State = "approval"
	}
	if v.State == "interrupted" {
		if _, err := c.resumeCandidate(s, c.models[s.Model.ID]); err == nil {
			v.ResumeAvailable = true
		} else {
			v.ResumeReason = err.Error()
		}
	}
	return v
}
func (c *Core) startPrompt(s *Session, text string, fromQueue bool, prepared ...PromptContent) error {
	if c.closed || c.active[s.ID] != nil || s.Time.Archived != 0 {
		return errors.New("任务运行中、已归档或客户端正在退出")
	}
	m, ok := c.models[s.Model.ID]
	if !ok {
		return errors.New("请先配置并选择模型")
	}
	key, _, e := c.modelKey(m, "", false)
	if e != nil {
		return e
	}
	oldMessages, oldHistory, oldQueue, oldState := s.Messages, s.History, s.Queue, s.LastState
	oldTodos, oldTask := s.Todos, s.Task
	policy := runtimePolicy(s)
	if isGoalMode(policy.Mode) && (effectiveMode(s) == modeRead || effectiveMode(s) == modePlan) {
		return errors.New("目标模式需要可维护待办的权限，请选择逐次审批、自动编辑或全权执行")
	}
	content := PromptContent{Text: text, ModelText: text}
	if len(prepared) > 0 {
		content = prepared[0]
	} else if fromQueue && len(s.Queue) > 0 && s.Queue[0].Content != nil {
		content = *s.Queue[0].Content
	}
	if len(content.Images) > 0 && !m.allowsImages() {
		return errors.New("当前模型设为仅文本；请在模型设置中切换自动或视觉模式")
	}
	for _, h := range s.History {
		if len(h.Images) > 0 && !m.allowsImages() {
			return errors.New("当前聊天包含图片历史，请选择视觉模型或新建聊天")
		}
	}
	routeReason := ""
	if policy.Mode == "auto" {
		spec, err := parseTaskContract(content.ModelText)
		if err != nil {
			return err
		}
		readOnly := effectiveMode(s) == modeRead || effectiveMode(s) == modePlan
		decision := taskrouter.Choose(content.Text, readOnly, spec != nil, policy.MaxRounds)
		if decision.Mode == "normal" && !readOnly && (len(content.Attachments) > 0 || len(content.Images) > 0 || len(content.PDFs) > 0) {
			decision = taskrouter.Decision{Mode: "goal", Reason: "attached task data"}
		}
		policy.Mode = decision.Mode
		routeReason = decision.Reason
		if isGoalMode(policy.Mode) && (effectiveMode(s) == modeRead || effectiveMode(s) == modePlan) {
			return errors.New("验收契约需要目标模式权限")
		}
	}
	s.Messages = append(s.Messages, DisplayMessage{ID: uid(), Type: "user", Text: content.Text, Attachments: content.Attachments, Images: content.Images, PDFs: pdfMetadata(content.PDFs)})
	s.History = append(s.History, ChatMessage{Role: "user", Content: content.ModelText, Images: content.Images, PDFs: content.PDFs})
	s.LastState = "running"
	s.Task = taskstate.New(s.Messages[len(s.Messages)-1].ID, len(s.History))
	s.Task.Progress.Required = isGoalMode(policy.Mode)
	s.Task.JournalVersion = 1
	s.Task.ResumeBinding = resumeBinding(s, m)
	if routeReason != "" {
		s.Task.RouteMode = policy.Mode
		s.Task.RouteReason = routeReason
	}
	if policy.Mode == "planned" {
		s.Task.Plan = planexecute.New()
	}
	s.Todos = nil // checklist belongs to this new turn, never the previous one
	if fromQueue {
		s.Queue = s.Queue[1:]
	}
	if e = c.save(s); e != nil {
		s.Messages, s.History, s.Queue, s.LastState = oldMessages, oldHistory, oldQueue, oldState
		s.Todos, s.Task = oldTodos, oldTask
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(policy.TaskMinutes)*time.Minute)
	c.active[s.ID] = cancel
	c.emit("session.execution.started", map[string]string{"sessionID": s.ID})
	c.wg.Add(1)
	go c.run(ctx, s.ID, m, key)
	return nil
}
func (c *Core) workflowRoute(w http.ResponseWriter, r *http.Request, s *Session, seg []string) bool {
	if len(seg) < 2 {
		return false
	}
	a := seg[1]
	busy := c.active[s.ID] != nil
	switch a {
	case "resume-task":
		if len(seg) != 2 || r.Method != "POST" {
			break
		}
		if e := c.startResume(s); e != nil {
			fail(w, 409, e.Error())
			return true
		}
		ok(w, true)
		return true
	case "runtime":
		if len(seg) != 2 || r.Method != "POST" {
			break
		}
		if busy || len(s.Queue) > 0 || s.Time.Archived != 0 {
			fail(w, 409, "运行中、有待处理队列或已归档时不可切换执行策略")
			return true
		}
		var req RuntimePolicy
		if e := decode(w, r, &req); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		req = req.Defaults()
		if e := req.Validate(); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		if isGoalMode(req.Mode) && (effectiveMode(s) == modeRead || effectiveMode(s) == modePlan) {
			fail(w, 400, "计划/只读权限下请使用普通模式")
			return true
		}
		old := s.Runtime
		s.Runtime = req
		if e := c.save(s); e != nil {
			s.Runtime = old
			fail(w, 500, e.Error())
			return true
		}
		ok(w, summary(s))
		c.emit("session.runtime.updated", map[string]string{"sessionID": s.ID})
		return true
	case "mode":
		if len(seg) != 2 || r.Method != "POST" {
			break
		}
		if busy || len(s.Queue) > 0 || s.Time.Archived != 0 {
			fail(w, 409, "运行中、有待处理队列或归档任务不可切换权限")
			return true
		}
		var req struct {
			Mode    string
			Confirm bool
		}
		if e := decode(w, r, &req); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		if !validMode(req.Mode) || (req.Mode == modeFull && !req.Confirm) {
			fail(w, 400, "无效权限模式或尚未确认无沙箱风险")
			return true
		}
		old := s.PermissionMode
		if isGoalMode(runtimePolicy(s).Mode) && (req.Mode == modeRead || req.Mode == modePlan) {
			fail(w, 400, "请先切换为普通执行模式")
			return true
		}
		s.PermissionMode = req.Mode
		if e := c.save(s); e != nil {
			s.PermissionMode = old
			fail(w, 500, e.Error())
			return true
		}
		ok(w, summary(s))
		c.emit("session.mode.updated", map[string]string{"sessionID": s.ID})
		return true
	case "inbox":
		if len(seg) == 2 && r.Method == "GET" {
			out := append([]QueuedPrompt(nil), s.Queue...)
			for i := range out {
				if out[i].Content != nil {
					p := *out[i].Content
					p.PDFs = pdfMetadata(p.PDFs)
					out[i].Content = &p
				}
			}
			if out == nil {
				out = []QueuedPrompt{}
			}
			ok(w, out)
			return true
		}
		if r.Method == "POST" && (len(seg) == 2 || (len(seg) == 3 && seg[2] == "steer")) {
			if !busy || c.closed || s.Time.Archived != 0 {
				fail(w, 409, "只能给正在运行的任务排队")
				return true
			}
			var req PromptRequest
			if e := decode(w, r, &req); e != nil {
				fail(w, 400, e.Error())
				return true
			}
			if len(s.Queue) >= 20 {
				fail(w, 400, "排队内容为空、过长或已达 20 条上限")
				return true
			}
			content, e := c.prepareWithTables(s, req)
			if e != nil {
				fail(w, 400, e.Error())
				return true
			}
			if len(content.Images) > 0 && !c.models[s.Model.ID].allowsImages() {
				fail(w, 400, "当前模型设为仅文本；请在模型设置中切换自动或视觉模式")
				return true
			}
			old := s.Queue
			s.Queue = append(s.Queue, QueuedPrompt{ID: uid(), Text: content.Text, Created: time.Now().UnixMilli(), Content: &content, Steering: len(seg) == 3})
			if e := c.save(s); e != nil {
				s.Queue = old
				fail(w, 500, e.Error())
				return true
			}
			ok(w, true)
			c.emit("session.queue.updated", map[string]string{"sessionID": s.ID})
			return true
		}
		if len(seg) == 3 && seg[2] == "resume" && r.Method == "POST" {
			if len(s.Queue) == 0 {
				fail(w, 400, "队列为空")
				return true
			}
			if e := c.startPrompt(s, s.Queue[0].Text, true); e != nil {
				fail(w, 400, e.Error())
				return true
			}
			ok(w, true)
			return true
		}
		if len(seg) == 3 && r.Method == "DELETE" {
			old := s.Queue
			next := make([]QueuedPrompt, 0, len(old))
			for _, q := range old {
				if q.ID != seg[2] {
					next = append(next, q)
				}
			}
			if len(old) == len(next) {
				fail(w, 404, "排队消息不存在")
				return true
			}
			s.Queue = next
			if e := c.save(s); e != nil {
				s.Queue = old
				fail(w, 500, e.Error())
				return true
			}
			ok(w, true)
			c.emit("session.queue.updated", map[string]string{"sessionID": s.ID})
			return true
		}
	}
	return false
}

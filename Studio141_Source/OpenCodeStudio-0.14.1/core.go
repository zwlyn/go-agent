package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"opencode-studio/internal/eventbus"
	"opencode-studio/internal/jobs"
	"opencode-studio/internal/message"
	"opencode-studio/internal/permission"
	sessionstore "opencode-studio/internal/session"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Model struct {
	ID               string `json:"id"`
	Provider         string `json:"provider,omitempty"`
	MaxOutput        int    `json:"maxOutput,omitempty"`
	FirstWaitSeconds int    `json:"firstWaitSeconds,omitempty"`
	IdleWaitSeconds  int    `json:"idleWaitSeconds,omitempty"`
	ReasoningEffort  string `json:"reasoningEffort,omitempty"`
	Name             string `json:"name"`
	BaseURL          string `json:"baseURL"`
	Model            string `json:"model"`
	KeyEnv           string `json:"keyEnv"`
	Context          int    `json:"context"`
	Stream           bool   `json:"stream"`
	Protocol         string `json:"protocol,omitempty"`
	Vision           bool   `json:"vision,omitempty"` // legacy config; false was also the unset default
	VisionMode       string `json:"visionMode,omitempty"`
	PDF              bool   `json:"pdf,omitempty"`
}
type ModelRef = message.ModelRef
type Location = sessionstore.Location
type Times = sessionstore.Times
type Part = message.Part
type DisplayMessage = message.DisplayMessage
type Diff = sessionstore.Diff
type Session = sessionstore.Session
type Permission = permission.Request
type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}
type sessionRepository interface {
	Load() ([]*Session, error)
	Save(*Session) error
	Delete(string) error
}
type Core struct {
	browserManager   *browserWindows
	browserHost      string
	terminals        map[string]*terminalSession
	logMu            sync.Mutex
	logReservations  map[string]map[string]int64
	jobs             *jobs.Manager
	childModelSlots  chan struct{}
	mcpConfig        map[string]MCPConfig
	mcp              map[string]*mcpConn
	mcpConnecting    bool
	mcpConnectCancel context.CancelFunc
	projects         map[string]Project
	preferences      Preferences
	mu               sync.Mutex
	fileMu           sync.Mutex
	root             string
	sessions         map[string]*Session
	models           map[string]Model
	keys             map[string]string
	sealedKeys       map[string]string
	codec            keyCodec
	active           map[string]context.CancelFunc
	permissions      permission.Service
	sessionStore     sessionRepository
	bus              *eventbus.Broker[Event]
	wg               sync.WaitGroup
	closed           bool
}

func NewCore(root string) (*Core, error) {
	c := &Core{root: root, sessions: map[string]*Session{}, models: map[string]Model{}, keys: map[string]string{}, sealedKeys: map[string]string{}, codec: platformKeyCodec(), active: map[string]context.CancelFunc{}, bus: eventbus.New[Event]()}
	for _, d := range []string{"sessions", "workspace"} {
		if e := os.MkdirAll(filepath.Join(root, d), 0700); e != nil {
			return nil, e
		}
	}
	if b, e := os.ReadFile(filepath.Join(root, "models.json")); e == nil {
		var disk map[string]diskModel
		if e = json.Unmarshal(b, &disk); e != nil {
			return nil, e
		}
		for id, m := range disk {
			c.models[id] = m.Model
			if m.SealedKey != "" {
				c.sealedKeys[id] = m.SealedKey
			}
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	c.sessionStore = sessionstore.New[Session](filepath.Join(root, "sessions"), func(s *Session) string { return s.ID })
	loaded, e := c.sessionStore.Load()
	if e != nil {
		return nil, e
	}
	for _, s := range loaded {
		s.Recover()
		c.sessions[s.ID] = s
	}
	if e := c.loadManagement(); e != nil {
		return nil, e
	}
	if e := c.loadJobs(); e != nil {
		return nil, e
	}
	if e := c.loadMCP(); e != nil {
		return nil, e
	}
	c.cleanupTableCache()
	return c, nil
}
func (c *Core) save(s *Session) error {
	s.Time.Updated = time.Now().UnixMilli()
	disk := s.DiskCopy()
	return c.sessionStore.Save(&disk)
}
func (c *Core) emit(t string, d any) { c.bus.Publish(Event{t, d}) }
func (c *Core) Close() {
	c.mu.Lock()
	c.closed = true
	c.permissions.Close()
	for _, t := range c.terminals {
		t.stop()
	}
	if c.jobs != nil {
		c.jobs.Stop()
	}
	if c.mcpConnectCancel != nil {
		c.mcpConnectCancel()
	}
	for _, m := range c.mcp {
		m.close()
	}
	for _, cancel := range c.active {
		cancel()
	}
	c.mu.Unlock()
	c.wg.Wait()
	if c.jobs != nil {
		c.jobs.Wait()
	}
	c.bus.Close()
}
func (c *Core) events(w http.ResponseWriter, r *http.Request) {
	f, yes := w.(http.Flusher)
	if !yes {
		fail(w, 500, "stream unsupported")
		return
	}
	q, unsubscribe := c.bus.Subscribe(256)
	defer unsubscribe()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(e Event) { b, _ := json.Marshal(e); fmt.Fprintf(w, "data: %s\n\n", b); f.Flush() }
	write(Event{"server.connected", nil})
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, open := <-q:
			if !open {
				return
			}
			write(e)
		case <-tick.C:
			fmt.Fprint(w, ": keepalive\n\n")
			f.Flush()
		}
	}
}
func validModel(m Model) error {
	for _, v := range []int{m.FirstWaitSeconds, m.IdleWaitSeconds} {
		if v != 0 && (v < 10 || v > 1800) {
			return errors.New("模型等待时间必须为 0（默认）或 10–1800 秒")
		}
	}
	if e := validateProvider(m); e != nil {
		return e
	}
	if m.VisionMode != "" && m.VisionMode != "auto" && m.VisionMode != "enabled" && m.VisionMode != "text_only" {
		return errors.New("无效的图片输入模式")
	}
	if m.Protocol != "" && m.Protocol != protocolChat && m.Protocol != protocolResponses && m.Protocol != protocolMessages {
		return errors.New("不支持的 API 协议")
	}
	u, e := url.Parse(m.BaseURL)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("Base URL 必须是 http(s) 地址，不能含凭据、查询或片段")
	}
	if strings.TrimSpace(m.Model) == "" || len(m.Model) > 300 {
		return errors.New("请输入模型 ID")
	}
	if m.Context < 0 || m.Context > 2000000 || (m.Context > 0 && m.Context < 2048) {
		return errors.New("上下文长度无效")
	}
	return nil
}
func (c *Core) route(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if c.terminalRoute(w, r) {
		return
	}
	if c.studioReviewRoute(w, r) {
		return
	}
	if c.mcpRoute(w, r) {
		return
	}
	if p == "/api/config/providers" && r.Method == "GET" {
		ok(w, providerProfiles)
		return
	}
	if p == "/api/event" && r.Method == "GET" {
		c.events(w, r)
		return
	}
	if r.Method == "POST" && (p == "/api/config/models/test" || p == "/api/config/models/discover") {
		c.probeModel(w, r, p == "/api/config/models/discover")
		return
	}
	if c.directoryRoute(w, r, pickLocalDirectory) {
		return
	}
	if c.tableRoute(w, r) {
		return
	}
	if c.toolLogRoute(w, r) {
		return
	}
	if c.workspaceRoute(w, r) {
		return
	}
	if c.searchRoute(w, r) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.projectRoute(w, r) {
		return
	}
	bad := func(e error) { fail(w, 400, e.Error()) }
	method := r.Method
	if p == "/api/model" && method == "GET" {
		out := []map[string]any{}
		for _, m := range c.models {
			out = append(out, map[string]any{"id": m.ID, "name": m.Name, "providerID": "go", "providerLabel": m.providerLabel(), "enabled": true, "visionMode": m.imageMode(), "pdf": m.PDF, "provider": m.providerKind(), "context": m.Context, "maxOutput": m.MaxOutput, "reasoningEffort": m.ReasoningEffort, "protocol": m.Protocol, "model": m.Model})
		}
		sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
		ok(w, out)
		return
	}
	if p == "/api/config/models" {
		switch method {
		case "GET":
			type configView struct {
				Model
				AuthSource  string `json:"authSource"`
				HasKey      bool   `json:"hasKey"`
				RememberKey bool   `json:"rememberKey"`
			}
			out := []configView{}
			for _, m := range c.models {
				key, source, e := c.modelKey(m, "", false)
				if e != nil {
					source = e.Error()
				}
				m.VisionMode = m.imageMode()
				m.Provider = m.providerKind()
				out = append(out, configView{m, source, key != "", c.sealedKeys[m.ID] != ""})
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
			ok(w, out)
			return
		case "POST":
			var req struct {
				Model
				APIKey      string `json:"apiKey"`
				RememberKey bool   `json:"rememberKey"`
				ForgetKey   bool   `json:"forgetKey"`
			}
			if e := decode(w, r, &req); e != nil {
				bad(e)
				return
			}
			m := req.Model
			m.BaseURL = normalizedBase(m.BaseURL)
			m.Model = strings.TrimSpace(m.Model)
			m.VisionMode = m.imageMode()
			m.Vision = m.VisionMode == "enabled"
			if m.Protocol == "" {
				if p, yes := profileByID(m.providerKind()); yes {
					m.Protocol = p.Protocol
				} else {
					m.Protocol = protocolChat
				}
			}
			m.Provider = m.providerKind()
			m.Name = strings.TrimSpace(m.Name)
			if m.Name == "" {
				m.Name = m.Model
			}
			if e := validModel(m); e != nil {
				bad(e)
				return
			}
			if m.ID == "" {
				m.ID = uid()
			} else if _, yes := c.models[m.ID]; !yes {
				fail(w, 404, "模型不存在")
				return
			}
			for id, task := range c.sessions {
				if task.Model.ID == m.ID && (c.active[id] != nil || len(task.Queue) > 0) {
					fail(w, 409, "该模型正在被任务使用或仍有排队消息，请先停止任务并清空队列")
					return
				}
			}
			old, had := c.models[m.ID]
			previousKey, previousBlob := c.keys[m.ID], c.sealedKeys[m.ID]
			newKey, newBlob := previousKey, previousBlob
			if !had || normalizedBase(old.BaseURL) != m.BaseURL || req.ForgetKey {
				newKey, newBlob = "", ""
			}
			if input := cleanKey(req.APIKey); input != "" {
				if req.ForgetKey {
					fail(w, 400, "不能同时清除并输入密钥")
					return
				}
				if strings.ContainsAny(input, "\r\n") || len(input) > 16384 {
					fail(w, 400, "API Key 格式无效")
					return
				}
				newKey, newBlob = input, ""
				if req.RememberKey {
					var e error
					newBlob, e = c.codec.seal(input, credentialScope(m))
					if e != nil {
						bad(e)
						return
					}
				}
			} else if req.RememberKey && newBlob == "" && newKey != "" {
				var e error
				newBlob, e = c.codec.seal(newKey, credentialScope(m))
				if e != nil {
					bad(e)
					return
				}
			}
			c.models[m.ID] = m
			if newKey != "" {
				c.keys[m.ID] = newKey
			} else {
				delete(c.keys, m.ID)
			}
			if newBlob != "" {
				c.sealedKeys[m.ID] = newBlob
			} else {
				delete(c.sealedKeys, m.ID)
			}
			if e := c.saveModels(); e != nil {
				if had {
					c.models[m.ID] = old
					c.keys[m.ID] = previousKey
					c.sealedKeys[m.ID] = previousBlob
				} else {
					delete(c.models, m.ID)
					delete(c.keys, m.ID)
					delete(c.sealedKeys, m.ID)
				}
				bad(e)
				return
			}
			ok(w, m)
			c.emit("model.updated", nil)
			return
		}
	}
	if p == "/api/session/status" && method == "GET" {
		out := map[string]TaskState{}
		for id, s := range c.sessions {
			out[id] = c.taskState(s)
		}
		ok(w, out)
		return
	}
	if p == "/api/session/active" && method == "GET" {
		out := map[string]bool{}
		for id := range c.active {
			out[id] = true
		}
		ok(w, out)
		return
	}
	if p == "/api/session" {
		if method == "GET" {
			out := []map[string]any{}
			for _, s := range c.sessions {
				if (s.Time.Archived != 0) != (r.URL.Query().Get("archived") == "true") {
					continue
				}
				out = append(out, summary(s))
			}
			sort.Slice(out, func(i, j int) bool { return out[i]["time"].(Times).Updated > out[j]["time"].(Times).Updated })
			ok(w, out)
			return
		}
		if method == "POST" {
			var req struct {
				Title    string
				Location Location
			}
			if e := decode(w, r, &req); e != nil {
				bad(e)
				return
			}
			dir := req.Location.Directory
			if dir == "" {
				dir = filepath.Join(c.root, "workspace")
			}
			dir, e := checkedDirectory(dir)
			if e != nil {
				bad(e)
				return
			}
			req.Title = strings.TrimSpace(req.Title)
			if len(req.Title) > 600 {
				fail(w, 400, "任务名称过长")
				return
			}
			if req.Title == "" {
				req.Title = "新任务"
			}
			s := &Session{PermissionMode: c.preferences.DefaultMode, ID: uid(), Title: req.Title, Location: Location{Directory: dir}, Messages: []DisplayMessage{}, History: []ChatMessage{}, Changes: []Diff{}}
			key := projectKey(dir)
			old, had := c.projects[key]
			c.ensureProject(dir, true)
			if e = c.saveProjects(); e != nil {
				if had {
					c.projects[key] = old
				} else {
					delete(c.projects, key)
				}
				fail(w, 500, "项目列表保存失败，未创建任务："+e.Error())
				return
			}
			if e = c.save(s); e != nil {
				fail(w, 500, "任务保存失败（项目已添加）："+e.Error())
				return
			}
			c.sessions[s.ID] = s
			ok(w, summary(s))
			return
		}
	}
	if strings.HasPrefix(p, "/api/experimental/session/") && strings.HasSuffix(p, "/context/usage") && method == "GET" {
		id := strings.Split(p, "/")[4]
		s := c.sessions[id]
		if s == nil {
			fail(w, 404, "会话不存在")
			return
		}
		budget := s.Budget
		if budget.Limit == 0 {
			m := c.models[s.Model.ID]
			system := sysPrompt + "\n" + policyPrompt(effectiveMode(s)) + "\nWorkspace: " + s.Location.Directory
			if networkEnabled(c.preferences) && (m.Context <= 0 || m.Context >= 8192) {
				system += networkPrompt
			}
			_, budget, _ = prepareHistoryWithTools(s.History, system, m.Context, runtimeTools(effectiveMode(s), len(sessionTableRefs(s, false)) > 0, m.Context, networkEnabled(c.preferences)), m.MaxOutput)
		}
		ok(w, map[string]any{"window": map[string]any{"limit": budget.Limit, "physicalLimit": budget.PhysicalLimit, "calibrationFactor": budget.CalibrationFactor, "measured": budget.MeasuredInput, "cachedInput": budget.CachedInput, "tools": budget.Tools, "eligibleTools": budget.EligibleTools, "toolTokens": budget.ToolTokens, "estimated": budget.Estimated, "reserve": budget.Reserve, "dropped": budget.Dropped, "shortened": budget.Shortened, "compacted": budget.Compacted, "recovered": budget.Recovered}})
		return
	}
	seg := strings.Split(strings.TrimPrefix(p, "/api/session/"), "/")
	if !strings.HasPrefix(p, "/api/session/") || len(seg) == 0 {
		fail(w, 404, "接口未实现")
		return
	}
	s := c.sessions[seg[0]]
	if s == nil {
		fail(w, 404, "任务不存在")
		return
	}
	busy := c.active[s.ID] != nil
	action := ""
	if len(seg) > 1 {
		action = seg[1]
	}
	if c.jobRoute(w, r, s, seg) {
		return
	}
	if c.terminalBusy(s.ID) && ((method == "PATCH" && action == "") || method == "DELETE" || action == "move") {
		fail(w, 409, "请先关闭该任务的交互终端")
		return
	}
	if c.jobBusy(s.ID) && ((method == "PATCH" && action == "") || (method == "POST" && (action == "model" || action == "mode" || action == "runtime" || action == "fork")) || method == "DELETE" || action == "move") {
		fail(w, 409, "请先取消或等待后台任务完成")
		return
	}
	if c.sessionManage(w, r, s, action) {
		return
	}
	if c.messageRoute(w, r, s, seg) {
		return
	}
	if c.workflowRoute(w, r, s, seg) {
		return
	}
	if len(seg) > 2 && action != "permission" {
		fail(w, 404, "接口未实现")
		return
	}
	switch {
	case method == "GET" && action == "":
		ok(w, summary(s))
		return
	case method == "GET" && action == "message":
		out := []DisplayMessage{}
		for i := len(s.Messages) - 1; i >= 0; i-- {
			out = append(out, s.Messages[i])
		}
		ok(w, out)
		return
	case method == "GET" && action == "project-context":
		ok(w, inspectProject(s.Location.Directory))
		return
	case method == "GET" && action == "task-state":
		ok(w, map[string]any{"state": s.LastState, "task": s.Task, "todos": s.Todos})
		return
	case method == "GET" && action == "todos":
		items := s.Todos
		if items == nil {
			items = []Todo{}
		}
		ok(w, items)
		return
	case method == "GET" && action == "diff":
		ok(w, s.Changes)
		return
	case method == "GET" && action == "permission" && len(seg) == 2:
		ok(w, c.permissions.List(s.ID))
		return
	case method == "PATCH" && action == "":
		if busy {
			fail(w, 409, "任务正在运行")
			return
		}
		var req struct {
			Title    *string
			Archived *bool
		}
		if e := decode(w, r, &req); e != nil {
			bad(e)
			return
		}
		if req.Archived != nil && *req.Archived && len(s.Queue) > 0 {
			fail(w, 409, "请先清空排队消息")
			return
		}
		if req.Title != nil {
			if strings.TrimSpace(*req.Title) == "" || len(*req.Title) > 300 {
				fail(w, 400, "聊天名称无效")
				return
			}
			s.Title = strings.TrimSpace(*req.Title)
		}
		if req.Archived != nil {
			if *req.Archived {
				s.Time.Archived = time.Now().UnixMilli()
			} else {
				s.Time.Archived = 0
			}
		}
		if e := c.save(s); e != nil {
			bad(e)
			return
		}
		ok(w, summary(s))
		return
	case method == "POST" && action == "model":
		if busy || len(s.Queue) > 0 {
			fail(w, 409, "任务正在运行")
			return
		}
		var req struct{ Model ModelRef }
		if e := decode(w, r, &req); e != nil {
			bad(e)
			return
		}
		if _, yes := c.models[req.Model.ID]; !yes {
			fail(w, 400, "请选择已配置模型")
			return
		}
		if s.Model.ID != req.Model.ID {
			s.Tokens = 0
			s.Budget = ContextBudget{}
		}
		s.Model = ModelRef{ID: req.Model.ID, ProviderID: "go"}
		if e := c.save(s); e != nil {
			bad(e)
			return
		}
		ok(w, summary(s))
		return
	case method == "POST" && action == "interrupt":
		c.cancelJobs(s.ID)
		if cancel := c.active[s.ID]; cancel != nil {
			cancel()
		}
		ok(w, true)
		return
	case method == "POST" && action == "permission" && len(seg) == 4 && seg[3] == "reply":
		if !c.permissions.Pending(s.ID, seg[2]) {
			fail(w, 404, "请求已结束")
			return
		}
		var req struct {
			Decision string
			Answers  [][]string
		}
		if e := decode(w, r, &req); e != nil {
			bad(e)
			return
		}
		if e := c.permissions.Resolve(s.ID, seg[2], req.Decision, req.Answers); e != nil {
			if errors.Is(e, permission.ErrNotPending) {
				fail(w, 404, "请求已结束")
			} else {
				bad(e)
			}
			return
		}
		ok(w, true)
		return
	case method == "POST" && action == "fork":
		if busy {
			fail(w, 409, "任务正在运行")
			return
		}
		b, _ := json.Marshal(s)
		var copy Session
		json.Unmarshal(b, &copy)
		copy.ID = uid()
		copy.Pinned = false
		copy.Unread = false
		copy.Title += " · 分叉"
		copy.Time.Archived = 0
		copy.Changes = []Diff{}
		copy.Queue = nil
		copy.Todos = nil
		copy.Task = nil
		copy.LastState = "idle"
		copy.PermissionMode = modeAsk
		if e := c.save(&copy); e != nil {
			bad(e)
			return
		}
		c.sessions[copy.ID] = &copy
		ok(w, summary(&copy))
		return
	case method == "POST" && action == "prompt":
		if busy || c.closed || s.Time.Archived != 0 {
			fail(w, 409, "任务运行中或已归档")
			return
		}
		var req PromptRequest
		if e := decode(w, r, &req); e != nil {
			bad(e)
			return
		}
		if len(s.Queue) > 0 {
			fail(w, 409, "任务有暂停的排队消息，请先继续或移除队列")
			return
		}
		content, e := c.prepareWithTables(s, req)
		if e != nil {
			bad(e)
			return
		}
		if e := c.startPrompt(s, content.Text, false, content); e != nil {
			bad(e)
			return
		}
		ok(w, true)
		return
	}
	fail(w, 404, "接口未实现")
}
func summary(s *Session) map[string]any {
	return map[string]any{"id": s.ID, "title": s.Title, "location": s.Location, "model": s.Model, "time": s.Time, "runtime": runtimePolicy(s), "permissionMode": effectiveMode(s), "lastState": s.LastState, "pinned": s.Pinned, "unread": s.Unread}
}

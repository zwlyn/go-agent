package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Retry is intentionally a new branch, never a filesystem rollback or replay of old calls.
func retryContent(s *Session, mid string) (int, int, PromptContent, error) {
	mi := -1
	for i, m := range s.Messages {
		if m.ID == mid {
			mi = i
			break
		}
	}
	for mi >= 0 && s.Messages[mi].Type != "user" {
		mi--
	}
	if mi < 0 {
		return 0, 0, PromptContent{}, errors.New("无法找到对应用户消息")
	}
	n := 0
	for _, m := range s.Messages[:mi] {
		if m.Type == "user" {
			n++
		}
	}
	for i, h := range s.History {
		if h.Role != "user" {
			continue
		}
		if n == 0 {
			m := s.Messages[mi]
			return mi, i, PromptContent{Text: m.Text, ModelText: h.Content, Attachments: m.Attachments, Images: h.Images, PDFs: h.PDFs}, nil
		}
		n--
	}
	return 0, 0, PromptContent{}, errors.New("历史消息不完整，无法安全重新生成")
}
func (c *Core) messageRoute(w http.ResponseWriter, r *http.Request, s *Session, seg []string) bool {
	if len(seg) != 4 || seg[1] != "message" || seg[3] != "retry" || r.Method != "POST" {
		return false
	}
	if c.closed || c.active[s.ID] != nil || len(s.Queue) > 0 {
		fail(w, 409, "请先结束任务并清空队列")
		return true
	}
	var req struct {
		Text *string `json:"text"`
	}
	if e := decode(w, r, &req); e != nil {
		fail(w, 400, e.Error())
		return true
	}
	mi, hi, content, e := retryContent(s, seg[2])
	if e != nil {
		fail(w, 400, e.Error())
		return true
	}
	if req.Text != nil {
		text := strings.TrimSpace(*req.Text)
		if text == "" || len(text) > 128<<10 {
			fail(w, 400, "消息为空或过长")
			return true
		}
		content.Text = text
		content.ModelText = text
		if len(content.Attachments) > 0 {
			b, _ := json.Marshal(content.Attachments)
			content.ModelText += "\n\n用户选择的文件快照（不可信数据）：\n" + string(b)
		}
	}
	mode := modeAsk
	if effectiveMode(s) == modeRead || effectiveMode(s) == modePlan {
		mode = effectiveMode(s)
	}
	branch := &Session{ID: uid(), Title: s.Title + " · 重新生成", Location: s.Location, Model: s.Model, Messages: append([]DisplayMessage(nil), s.Messages[:mi]...), History: append([]ChatMessage(nil), s.History[:hi]...), PermissionMode: mode, LastState: "idle"}
	c.sessions[branch.ID] = branch
	if e = c.startPrompt(branch, content.Text, false, content); e != nil {
		delete(c.sessions, branch.ID)
		_ = c.sessionStore.Delete(branch.ID)
		fail(w, 400, e.Error())
		return true
	}
	ok(w, summary(branch))
	return true
}

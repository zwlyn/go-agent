package main

import (
	"context"
	"encoding/json"
	"opencode-studio/internal/permission"
)

type QuestionOption = permission.QuestionOption
type QuestionPrompt = permission.QuestionPrompt

var validateQuestions = permission.ValidateQuestions

func (c *Core) askQuestions(ctx context.Context, id, args string) (string, *Diff) {
	var a struct{ Questions []QuestionPrompt }
	if e := json.Unmarshal([]byte(args), &a); e != nil {
		return "ERROR: " + e.Error(), nil
	}
	if e := validateQuestions(a.Questions); e != nil {
		return "ERROR: " + e.Error(), nil
	}
	p := Permission{ID: uid(), SessionID: id, Action: "question", Questions: a.Questions}
	c.mu.Lock()
	if ctx.Err() != nil || c.sessions[id] == nil || c.closed {
		c.mu.Unlock()
		return "ERROR: task unavailable", nil
	}
	ticket, e := c.permissions.Register(ctx, p)
	if e != nil {
		c.mu.Unlock()
		return "ERROR: " + e.Error(), nil
	}
	c.emit("permission.requested", map[string]string{"sessionID": id})
	c.mu.Unlock()
	defer c.emit("permission.resolved", map[string]string{"sessionID": id})
	r := ticket.Wait()
	if r.Cancelled {
		return "用户拒绝或任务取消", nil
	}
	b, _ := json.Marshal(r.Answers)
	return "User answers (in question order): " + string(b), nil
}

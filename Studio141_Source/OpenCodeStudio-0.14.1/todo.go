package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"opencode-studio/internal/planexecute"
	sessionstore "opencode-studio/internal/session"
	"strings"
)

type Todo = sessionstore.Todo

func validateTodos(todos []Todo) error {
	if todos == nil || len(todos) > 24 {
		return errors.New("需要 0–24 项待办数组")
	}
	active := 0
	for _, t := range todos {
		if strings.TrimSpace(t.Content) == "" || len(t.Content) > 320 {
			return errors.New("待办内容为空或过长")
		}
		switch t.Status {
		case "pending", "completed", "cancelled":
		case "in_progress":
			active++
		default:
			return errors.New("无效待办状态")
		}
	}
	if active > 1 {
		return errors.New("最多一个进行中待办")
	}
	return nil
}
func todoDefinition() map[string]any {
	return toolDef("todowrite", "Replace this task's checklist. Use for multi-step tasks; at most 24 items and at most one in_progress item at a time. Each content must be nonempty and at most 320 bytes. Mark completed only after verifying actual work. This does not modify project files.", map[string]any{"todos": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"content": str, "status": map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "completed", "cancelled"}}}, "required": []string{"content", "status"}, "additionalProperties": false}}}, "todos")
}
func (c *Core) updateTodos(ctx context.Context, id, args string) (string, error) {
	var v struct {
		Todos  []Todo          `json:"todos"`
		Memory json.RawMessage `json:"memory"`
	}
	if e := json.Unmarshal([]byte(args), &v); e != nil {
		return "", e
	}
	if e := validateTodos(v.Todos); e != nil {
		return "", e
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return "", e
	}
	s := c.sessions[id]
	if s == nil {
		return "", errors.New("任务不存在")
	}
	old, oldTask := s.Todos, s.Task
	next := s.Task
	if next != nil && (next.Plan != nil || v.Memory != nil) {
		next = next.Clone()
	}
	if next != nil && next.Plan != nil {
		items := make([]planexecute.Item, len(v.Todos))
		for i, t := range v.Todos {
			items[i] = planexecute.Item{Content: t.Content, Status: t.Status}
		}
		if e := next.Plan.Apply(items); e != nil {
			return "", e
		}
		v.Todos = make([]Todo, 0, len(items))
		for _, item := range next.Plan.Items() {
			v.Todos = append(v.Todos, Todo{Content: item.Content, Status: item.Status})
		}
	}
	if v.Memory != nil {
		if !isGoalMode(runPolicy(s).Mode) || effectiveMode(s) == modePlan || effectiveMode(s) == modeRead {
			return "", errors.New("task memory requires a goal or verification run")
		}
		var texts []string
		if e := json.Unmarshal(v.Memory, &texts); e != nil {
			return "", e
		}
		if e := next.Pin(texts, s.History); e != nil {
			return "", e
		}
	}
	if next != nil {
		s.Task = next
	}
	s.Todos = v.Todos
	if e := c.save(s); e != nil {
		s.Todos, s.Task = old, oldTask
		return "", e
	}
	c.emit("session.todo.updated", map[string]string{"sessionID": id})
	n := 0
	for _, t := range v.Todos {
		if t.Status == "completed" {
			n++
		}
	}
	result := fmt.Sprintf("Checklist updated: %d/%d completed", n, len(v.Todos))
	if s.Task != nil && s.Task.Plan != nil {
		result += "; plan phase: " + s.Task.Plan.Phase
	}
	if v.Memory != nil {
		result += fmt.Sprintf("; working memory: %d excerpts", len(s.Task.Notes))
	}
	return result, nil
}

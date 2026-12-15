package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"opencode-studio/internal/providerretry"
	sessionstore "opencode-studio/internal/session"
	"os"
	"strings"
	"time"
)

// Per-session policy, snapshotted by run. Zero fields migrate older settings.
type RuntimePolicy = sessionstore.RuntimePolicy

func runtimePolicy(s *Session) RuntimePolicy {
	if s == nil {
		return (RuntimePolicy{}).Defaults()
	}
	p := s.Runtime.Defaults()
	if p.Validate() != nil {
		return (RuntimePolicy{}).Defaults()
	}
	return p
}

// The selected route is fixed at task creation. Session settings retain auto.
func runPolicy(s *Session) RuntimePolicy {
	p := runtimePolicy(s)
	if p.Mode == "auto" {
		p.Mode = "goal"
		if s != nil && s.Task != nil {
			switch s.Task.RouteMode {
			case "normal", "goal", "planned":
				p.Mode = s.Task.RouteMode
			}
		}
	}
	return p
}

const goalPrompt = "Goal mode: maintain a concrete checklist with todowrite, including acceptance criteria and verification appropriate to the task. At least one successful non-checklist tool observation is required for explicit goal mode. Use normal mode for pure conversation. Only mark an item completed after actual work and verification. Do not mark items complete just to stop. If blocked or needing user input, explain the blocker. The harness may ask you to continue if the checklist is incomplete."
const notStartedToolResult = "ERROR: Tool was not started; do not treat this as a successful result."
const pendingToolResult = "ERROR: Tool outcome not recorded. The operation may have run before interruption; inspect actual state before any retry. Never blindly repeat a side-effecting action."

// A typed HTTP rejection, before any streamed data/tool execution. Only explicit transient
// statuses are retried; no auth errors, malformed requests, or partial stream replays.
type providerHTTPError struct {
	status      int
	message     string
	retryAdvice providerretry.Advice
}

func (e *providerHTTPError) Error() string { return e.message }
func retryDelay(err error, attempt int, now time.Time) (time.Duration, bool) {
	var e *providerHTTPError
	if isContextOverflow(err) || !errors.As(err, &e) {
		return 0, false
	}
	return e.retryAdvice.Delay(e.status, attempt, now)
}
func waitRetry(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Bounded line-oriented read, preserving offsets even if output is capped. For very long
// lines return an explicit error rather than silently skipping bytes.
func readPage(ctx context.Context, path string, offset, limit int) (string, error) {
	if offset == 0 {
		offset = 1
	}
	if limit == 0 {
		limit = 2000
	}
	if offset < 1 || offset > 10_000_000 || limit < 1 || limit > 2000 {
		return "", errors.New("offset 必须为 1–10000000，limit 为 1–2000")
	}
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("不是普通文件")
	}
	// A ceiling bounds pathological local scans; reading the entire file into memory is avoided.
	if st.Size() > 256<<20 {
		return "", errors.New("文件超过 256 MiB 分页扫描上限")
	}
	return readPageReader(ctx, f, offset, limit)
}

// Caller owns file safety and offset/limit validation.
func readPageReader(ctx context.Context, input io.Reader, offset, limit int) (string, error) {
	r := bufio.NewReaderSize(input, 32<<10)
	var b strings.Builder
	line := 0
	returned := 0
	for {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		text, eof, e := previewLine(ctx, r)
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", e
		}
		line++

		if line >= offset {
			entry := fmt.Sprintf("%d: %s\n", line, text)
			if returned >= limit || b.Len()+len(entry) > 50<<10 {
				if returned == 0 {
					return "", fmt.Errorf("第 %d 行超过输出预算", line)
				}
				fmt.Fprintf(&b, "[next_offset=%d; more lines remain]", line)
				return b.String(), nil
			}
			b.WriteString(entry)
			returned++
		}
		if eof {
			break
		}
	}
	fmt.Fprintf(&b, "[EOF; returned %d lines; last line %d]", returned, line)
	return b.String(), nil
}

// Steering is persisted in the normal inbox, but consumed before the next model request,
// never interleaved with an unfinished tool batch. Caller holds c.mu.
func hasSteering(q []QueuedPrompt) bool {
	for _, x := range q {
		if x.Steering {
			return true
		}
	}
	return false
}
func (c *Core) consumeSteering(s *Session) (bool, error) {
	i := -1
	for j, x := range s.Queue {
		if x.Steering {
			i = j
			break
		}
	}
	if i < 0 {
		return false, nil
	}
	q := s.Queue[i]
	p := PromptContent{Text: q.Text, ModelText: q.Text}
	if q.Content != nil {
		p = *q.Content
	}
	oldM, oldH, oldQ, oldTask := s.Messages, s.History, s.Queue, s.Task
	s.Messages = append(s.Messages, DisplayMessage{ID: uid(), Type: "user", Text: p.Text, Attachments: p.Attachments, Images: p.Images, PDFs: pdfMetadata(p.PDFs)})
	s.History = append(s.History, ChatMessage{Role: "user", Content: p.ModelText, Images: p.Images, PDFs: p.PDFs})
	if s.Task != nil {
		s.Task = s.Task.Clone()
		s.Task.Steering = append(s.Task.Steering, len(s.History))
	}
	s.Queue = append(append([]QueuedPrompt(nil), s.Queue[:i]...), s.Queue[i+1:]...)
	if e := c.save(s); e != nil {
		s.Messages, s.History, s.Queue, s.Task = oldM, oldH, oldQ, oldTask
		return false, e
	}
	c.emit("session.steering.delivered", map[string]string{"sessionID": s.ID})
	return true, nil
}

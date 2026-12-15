// Package runcontrol manages bounded execution independent of agent or model protocol.
package runcontrol

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

type ReadLoopGuard struct{ recent []string }
type Observation struct{ Tool, Args, Result string }

func (g *ReadLoopGuard) Record(obs []Observation, eligible bool) int {
	sig := ""
	if eligible && len(obs) > 0 {
		b, _ := json.Marshal(obs)
		sig = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	g.recent = append(g.recent, sig)
	if len(g.recent) > 10 {
		g.recent = g.recent[len(g.recent)-10:]
	}
	if sig == "" {
		return 0
	}
	n := 0
	for _, s := range g.recent {
		if s == sig {
			n++
		}
	}
	return n
}

// Inference timeout is separate from task timeout. Protocol parsers report real
// progress, not SSE pings. Generation rejects obsolete timer callbacks.
type modelWaitKey struct{}
type ModelWaitError struct {
	First bool
	Limit time.Duration
}

func (e *ModelWaitError) Error() string {
	if e.First {
		return fmt.Sprintf("模型在 %s 内没有返回有效内容（可能仍在预填充或服务异常）；请求已停止，未执行未完成的工具", e.Limit)
	}
	return fmt.Sprintf("模型连续 %s 没有有效输出（包括仅心跳的连接）；请求已停止，未执行未完成的工具", e.Limit)
}

type ModelWaitGuard struct {
	mu         sync.Mutex
	cancel     context.CancelCauseFunc
	timer      *time.Timer
	generation uint64
	stopped    bool
	idle       time.Duration
}

func StartModelWait(parent context.Context, first, idle time.Duration) (context.Context, *ModelWaitGuard) {
	ctx, cancel := context.WithCancelCause(parent)
	g := &ModelWaitGuard{cancel: cancel, idle: idle}
	g.mu.Lock()
	g.arm(first, true)
	g.mu.Unlock()
	return context.WithValue(ctx, modelWaitKey{}, g), g
}
func (g *ModelWaitGuard) arm(limit time.Duration, first bool) {
	g.generation++
	gen := g.generation
	if g.timer != nil {
		g.timer.Stop()
	}
	g.timer = time.AfterFunc(limit, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !g.stopped && g.generation == gen {
			g.stopped = true
			g.cancel(&ModelWaitError{First: first, Limit: limit})
		}
	})
}
func MarkModelProgress(ctx context.Context) {
	g, _ := ctx.Value(modelWaitKey{}).(*ModelWaitGuard)
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.stopped && ctx.Err() == nil {
		g.arm(g.idle, false)
	}
}
func (g *ModelWaitGuard) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	if g.timer != nil {
		g.timer.Stop()
	}
	g.cancel(nil)
}

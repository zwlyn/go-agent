package toolengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Policy describes availability and authority separately. Availability is not
// permission to perform side effects: handlers must still check actual resources.
type Policy struct {
	Base, ReadOnly, PlanOnly, WorkspaceWrite, Network, Child bool
	Tables, History, Browser, CodeMap                        bool
	MinWindow                                                int
}
type Selection struct {
	Mode                                     string
	Window                                   int
	Tables, Network, History, Browser, Child bool
	BaseOnly, ExtrasOnly, CodeMap            bool
}

func (p Policy) AllowsMode(mode string) bool {
	return (mode != "read_only" && mode != "plan") || p.ReadOnly || (mode == "plan" && p.PlanOnly)
}
func (p Policy) Visible(s Selection) bool {
	if p.CodeMap && !s.CodeMap {
		return false
	}
	if s.Child {
		return p.Child
	}
	if !p.AllowsMode(s.Mode) || s.BaseOnly && !p.Base || s.ExtrasOnly && !p.History && !p.Browser {
		return false
	}
	w := s.Window
	if w <= 0 {
		w = 32768
	}
	return w >= p.MinWindow && (!p.Tables || s.Tables) && (!p.Network || s.Network) && (!p.History || s.History) && (!p.Browser || s.Browser)
}

type Call struct{ ID, Name, Arguments string }
type Status string

const (
	Finished    Status = "finished"
	Failed      Status = "failed"
	Denied      Status = "denied"
	Interrupted Status = "interrupted"
)

type Result[T any] struct {
	Text      string
	Value     T
	Status    Status
	Duration  time.Duration
	Preflight bool // handler was not entered; no tool operation was performed
}
type Handler[S, T any] func(context.Context, S, Call) Result[T]

// Middleware is applied only to a resolved, validated and mode-authorized handler.
// It is a trusted Go extension point, not a model-configurable hook.
type Middleware[S, T any] func(Handler[S, T]) Handler[S, T]

type Entry[S, T any] struct {
	Definition map[string]any
	Policy     Policy
	Run        Handler[S, T]
}

// Registry is built once, then read concurrently. Entries and definitions are
// privately owned; callers cannot mutate schemas through returned projections.
type Registry[S, T any] struct {
	entries    map[string]Entry[S, T]
	order      []string
	middleware []Middleware[S, T]
}

func Name(d map[string]any) string {
	f, _ := d["function"].(map[string]any)
	n, _ := f["name"].(string)
	return n
}
func clone(d map[string]any) map[string]any {
	b, e := json.Marshal(d)
	if e != nil {
		panic(e)
	}
	var out map[string]any
	if e = json.Unmarshal(b, &out); e != nil {
		panic(e)
	}
	return out
}
func NewRegistry[S, T any](entries []Entry[S, T], middleware ...Middleware[S, T]) (*Registry[S, T], error) {
	r := &Registry[S, T]{entries: make(map[string]Entry[S, T]), middleware: append([]Middleware[S, T](nil), middleware...)}
	for _, m := range r.middleware {
		if m == nil {
			return nil, errors.New("nil middleware")
		}
	}
	for _, e := range entries {
		n := Name(e.Definition)
		if n == "" || e.Run == nil {
			return nil, errors.New("tool definition and handler required")
		}
		if _, ok := r.entries[n]; ok {
			return nil, fmt.Errorf("duplicate tool %q", n)
		}
		p := e.Policy
		if (p.ReadOnly || p.PlanOnly) && p.WorkspaceWrite || p.Child && (!p.ReadOnly || p.Network || p.Browser || p.Tables || p.History) {
			return nil, fmt.Errorf("contradictory tool authority %q", n)
		}
		f := e.Definition["function"].(map[string]any)
		if f["parameters"] == nil {
			return nil, fmt.Errorf("missing tool schema %q", n)
		}
		if _, err := json.Marshal(e.Definition); err != nil {
			return nil, err
		}
		e.Definition = clone(e.Definition)
		e.Run = r.wrap(e.Run)
		if e.Run == nil {
			return nil, fmt.Errorf("nil wrapped handler %q", n)
		}
		r.entries[n] = e
		r.order = append(r.order, n)
	}
	return r, nil
}
func (r *Registry[S, T]) wrap(h Handler[S, T]) Handler[S, T] {
	for i := len(r.middleware) - 1; i >= 0; i-- {
		h = r.middleware[i](h)
	}
	return h
}
func (r *Registry[S, T]) Policy(name string) (Policy, bool) {
	e, ok := r.entries[name]
	return e.Policy, ok
}
func (r *Registry[S, T]) Definitions(s Selection) []map[string]any {
	out := []map[string]any{}
	for _, n := range r.order {
		e := r.entries[n]
		if e.Policy.Visible(s) {
			out = append(out, clone(e.Definition))
		}
	}
	return out
}

// Snapshot binds the exact schemas offered to a model turn, including dynamic
// tools. It never falls back to an unadvertised handler.
type Snapshot struct{ schemas map[string]map[string]any }

func NewSnapshot(defs []map[string]any) (Snapshot, error) {
	s := Snapshot{schemas: make(map[string]map[string]any, len(defs))}
	for _, d := range defs {
		n := Name(d)
		if n == "" {
			return Snapshot{}, errors.New("invalid advertised tool")
		}
		if _, ok := s.schemas[n]; ok {
			return Snapshot{}, fmt.Errorf("duplicate advertised tool %q", n)
		}
		f := d["function"].(map[string]any)
		raw, e := json.Marshal(f["parameters"])
		if e != nil {
			return Snapshot{}, e
		}
		var schema map[string]any
		if e = json.Unmarshal(raw, &schema); e != nil {
			return Snapshot{}, e
		}
		if schema == nil {
			return Snapshot{}, fmt.Errorf("missing advertised schema %q", n)
		}
		s.schemas[n] = schema
	}
	return s, nil
}
func (s Snapshot) Validate(c Call) error {
	schema, ok := s.schemas[c.Name]
	if !ok {
		return fmt.Errorf("当前请求禁止调用未开放工具 %q", c.Name)
	}
	var value any
	if e := json.Unmarshal([]byte(c.Arguments), &value); e != nil {
		return e
	}
	return ValidateValue(value, schema, "arguments")
}

// Resolver supplies dynamic handlers after the exact advertised schema has
// been checked. It cannot bypass the static mode guard.
type Resolver[S, T any] func(string) (Handler[S, T], Policy, bool)

// Execute is the model-call entry point and requires an immutable advertised
// snapshot. Missing snapshots never silently enter a trusted execution path.
func (r *Registry[S, T]) Execute(ctx context.Context, scope S, c Call, mode string, snapshot *Snapshot, dynamic Resolver[S, T]) Result[T] {
	if snapshot == nil {
		return Result[T]{Text: "ERROR: missing advertised tool snapshot", Status: Failed, Preflight: true}
	}
	return r.execute(ctx, scope, c, mode, snapshot, dynamic)
}

// ExecuteTrusted is restricted to internal static adapters (e.g. shell to
// run_command). It cannot resolve external tools. Context, mode and resource
// approvals still apply; the caller constructs the arguments itself.
func (r *Registry[S, T]) ExecuteTrusted(ctx context.Context, scope S, c Call, mode string) Result[T] {
	return r.execute(ctx, scope, c, mode, nil, nil)
}
func (r *Registry[S, T]) execute(ctx context.Context, scope S, c Call, mode string, snapshot *Snapshot, dynamic Resolver[S, T]) (res Result[T]) {
	start := time.Now()
	defer func() {
		if recover() != nil {
			res = Result[T]{Text: "ERROR: tool executor crashed; outcome unknown. Inspect actual state before retrying.", Status: Interrupted}
		}
		res.Duration = time.Since(start)
		if ctx.Err() != nil {
			res.Status = Interrupted
		}
	}()
	fail := func(err error) Result[T] {
		return Result[T]{Text: "ERROR: " + err.Error(), Status: Failed, Preflight: true}
	}
	if e := ctx.Err(); e != nil {
		return fail(e)
	}
	if snapshot != nil {
		if e := snapshot.Validate(c); e != nil {
			return fail(e)
		}
	}
	e, ok := r.entries[c.Name]
	if !ok && dynamic != nil {
		e.Run, e.Policy, ok = dynamic(c.Name)
		if ok && e.Run != nil {
			e.Run = r.wrap(e.Run)
		}
	}
	if !ok || e.Run == nil {
		return fail(fmt.Errorf("未知工具: %s", c.Name))
	}
	if !e.Policy.AllowsMode(mode) {
		return fail(errors.New("只读模式禁止修改文件和执行命令"))
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	res = e.Run(ctx, scope, c)
	if res.Status == "" {
		res.Status = LegacyStatus(res.Text)
	}
	return res
}

// LegacyStatus is only for pre-registry handlers. New handlers should return a
// typed status; avoid scattering prefix parsing across runtimes.
func LegacyStatus(text string) Status {
	switch {
	case strings.HasPrefix(text, "用户拒绝"):
		return Denied
	case strings.HasPrefix(text, "ERROR:"), strings.HasPrefix(text, "命令失败"), strings.HasPrefix(text, "未知工具"):
		return Failed
	default:
		return Finished
	}
}

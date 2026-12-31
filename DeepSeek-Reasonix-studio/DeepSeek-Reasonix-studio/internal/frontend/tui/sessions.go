package tui

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"reasonix/internal/base/i18n"
	"reasonix/internal/frontend/termrender"
)

const pickerRows = 8

// unreadMark leads a picker row whose last turn finished while nobody looked.
const unreadMark = "●"

// focusState tracks the terminal's own focus report. A terminal that never
// reports focus leaves it at the zero value, which reads as focused.
type focusState struct{ blurred, owed bool }

// report takes a focus or blur message. Regaining focus settles a view the
// blurred terminal could not honestly mark.
func (f *focusState) report(msg tea.Msg, mark func() tea.Cmd) tea.Cmd {
	_, gained := msg.(tea.FocusMsg)
	f.blurred = !gained
	if !gained || !f.owed {
		return nil
	}
	f.owed = false
	return mark()
}

// viewedOnTurnEnd marks the conversation seen only while the terminal has
// focus; a turn that ends behind another window stays unread until it returns.
func (m *model) viewedOnTurnEnd() tea.Cmd {
	if m.focus.blurred {
		m.focus.owed = true
		return nil
	}
	return m.markViewed()
}

// viewedAtStart marks the open conversation seen, unless the picker is about
// to choose another one: the resume that follows marks that one instead.
func (m *model) viewedAtStart() tea.Cmd {
	if m.opts.PickSession {
		return nil
	}
	return m.markViewed()
}

// markViewed tells the kernel the conversation on screen has been seen. A
// refusal is shown like any other failed call: the mark then stays.
func (m *model) markViewed() tea.Cmd {
	return m.call("viewed", m.client.MarkViewed)
}

// SessionInfo is one saved conversation of this workspace.
type SessionInfo struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Title    string    `json:"title"`
	Turns    int       `json:"turns"`
	Current  bool      `json:"current"`
	Unread   bool      `json:"unread"`
	Modified time.Time `json:"modified"`
}

func (c *Client) Sessions(ctx context.Context) ([]SessionInfo, error) {
	var out []SessionInfo
	err := c.do(ctx, http.MethodGet, "/sessions", nil, &out)
	return out, err
}

// MarkViewed clears the unread mark on the conversation this runtime has open.
func (c *Client) MarkViewed(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/sessions/viewed", nil, nil)
}

// RenameSession sets the title of the saved conversation listed under name.
func (c *Client) RenameSession(ctx context.Context, name, title string) error {
	return c.do(ctx, http.MethodPost, "/sessions/rename", map[string]string{"id": name, "title": title}, nil)
}

// DeleteSession erases the saved conversation listed under name.
func (c *Client) DeleteSession(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/delete-session", map[string]string{"name": name}, nil)
}

// Resume binds the runtime to the saved conversation at path.
func (c *Client) Resume(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodPost, "/resume", map[string]string{"path": path}, nil)
}

// sessionPicker chooses a saved conversation to continue. query narrows the
// list as it is typed; sel indexes the narrowed list.
type sessionPicker struct {
	all   []SessionInfo
	query string
	sel   int
	// arming is the path a first Ctrl+D marked for deletion; notice is the last refusal.
	arming string
	notice string
}

type (
	sessionsMsg struct {
		list []SessionInfo
		err  error
	}
	resumedMsg struct{ err error }
	deletedMsg struct {
		path string
		err  error
	}
)

func (m *model) openPicker() tea.Cmd {
	return func() tea.Msg {
		list, err := m.client.Sessions(m.ctx)
		return sessionsMsg{list: list, err: err}
	}
}

// onSessions opens the picker on the first conversation that is not the one
// already open, since that is the one worth switching to.
func (m *model) onSessions(msg sessionsMsg) tea.Cmd {
	among := m.opts.PickAmong
	m.opts.PickAmong = nil
	if msg.err != nil {
		m.tr.AddNotice("error", "sessions: "+msg.err.Error())
		return m.commit()
	}
	if len(among) > 0 {
		msg.list = slices.DeleteFunc(msg.list, func(s SessionInfo) bool { return !slices.Contains(among, s.Path) })
	}
	if len(msg.list) == 0 {
		m.tr.AddNotice("warn", i18n.M.NoSessionToResume)
		return m.commit()
	}
	p := &sessionPicker{all: msg.list}
	for i, s := range msg.list {
		if !s.Current {
			p.sel = i
			break
		}
	}
	m.picker = p
	return nil
}

func sessionLabel(s SessionInfo) string {
	title := s.Title
	if title == "" {
		title = "(no user message yet)"
	}
	return fmt.Sprintf("%d turns · %s", s.Turns, title)
}

func (p *sessionPicker) shown() []SessionInfo {
	if p.query == "" {
		return p.all
	}
	q := strings.ToLower(p.query)
	var out []SessionInfo
	for _, s := range p.all {
		if strings.Contains(strings.ToLower(sessionLabel(s)), q) {
			out = append(out, s)
		}
	}
	return out
}

// pickerKey takes every key while the picker is open: it is modal, and what
// is typed filters the list rather than reaching the composer.
func (m *model) pickerKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	p := m.picker
	if p == nil {
		return nil, false
	}
	items := p.shown()
	k := msg.String()
	arming := p.arming
	p.arming, p.notice = "", ""
	switch k {
	case "ctrl+d":
		if p.sel >= len(items) {
			break
		}
		if s := items[p.sel]; arming != s.Path {
			p.arming = s.Path
		} else {
			return m.deleteSession(s), true
		}
	case "esc":
		m.picker = nil
	case "up", "ctrl+p":
		p.sel = max(p.sel-1, 0)
	case "down", "tab", "ctrl+n":
		p.sel = min(p.sel+1, max(len(items)-1, 0))
	case "enter":
		if p.sel < len(items) {
			return m.pickSession(items[p.sel]), true
		}
	case "backspace":
		if p.query != "" {
			_, size := utf8.DecodeLastRuneInString(p.query)
			p.query, p.sel = p.query[:len(p.query)-size], 0
		}
	default:
		if msg.Text != "" {
			p.query, p.sel = p.query+msg.Text, 0
		}
	}
	return nil, true
}

func (m *model) deleteSession(s SessionInfo) tea.Cmd {
	return func() tea.Msg { return deletedMsg{path: s.Path, err: m.client.DeleteSession(m.ctx, s.Name)} }
}

// onDeleted drops the erased row and keeps the picker open for the next one;
// a refusal stays on the picker, where the user is looking.
func (m *model) onDeleted(msg deletedMsg) tea.Cmd {
	p := m.picker
	if p == nil {
		return nil
	}
	if msg.err != nil {
		p.notice = fmt.Sprintf(i18n.M.ResumeDeleteFailedFmt, msg.err.Error())
		return nil
	}
	p.all = slices.DeleteFunc(p.all, func(s SessionInfo) bool { return s.Path == msg.path })
	p.sel = min(p.sel, max(len(p.shown())-1, 0))
	return nil
}

func (m *model) pickSession(s SessionInfo) tea.Cmd {
	m.picker = nil
	switch {
	case s.Current:
		m.tr.AddNotice("info", i18n.M.ResumeAlreadyActive)
		return m.commit()
	case m.tr.Running:
		m.tr.AddNotice("warn", i18n.M.ResumeBusy)
		return m.commit()
	}
	return func() tea.Msg { return resumedMsg{err: m.client.Resume(m.ctx, s.Path)} }
}

// onResumed starts the screen over on the conversation it switched to. Full
// screen, the old transcript goes; inline, the terminal keeps what it printed
// and the resumed conversation follows under a title.
func (m *model) onResumed(msg resumedMsg) tea.Cmd {
	if msg.err != nil {
		m.tr.AddNotice("error", "resume: "+msg.err.Error())
		return m.commit()
	}
	m.resetScreen()
	view := m.markViewed()
	title := m.emit(func(int, bool) string { return termrender.Accent("◆ ") + termrender.Bold(i18n.M.ResumedTitle) })
	return tea.Sequence(title, view, m.fetchHistory(true), tea.Batch(m.fetchStatus(), m.fetchTodosForRebuild(), m.fetchMeters()))
}

// resetScreen drops the transcript this screen drew, for a conversation that
// is about to be drawn again from its record.
func (m *model) resetScreen() {
	m.tr = Transcript{next: m.tr.next, ReceiptLine: m.tr.ReceiptLine}
	m.committed, m.sayShown = map[int]bool{}, map[int]int{}
	m.todos, m.ask, m.menu = nil, nil, nil
	if m.scr != nil {
		m.scr.blocks, m.scr.sel, m.scr.follow = nil, selection{}, true
	}
}

func (m *model) pickerPanel() []string {
	p := m.picker
	items := p.shown()
	width := max(m.width-8, 12)
	lines := []string{termrender.Accent(i18n.M.ResumePickTitle)}
	if p.query != "" {
		lines = append(lines, "  "+termrender.Dim(i18n.M.ResumePickSearch)+p.query)
	}
	if len(items) == 0 {
		lines = append(lines, termrender.Dim("  "+i18n.M.ResumePickNoMatch))
	}
	start := max(min(p.sel-pickerRows/2, len(items)-pickerRows), 0)
	end := min(start+pickerRows, len(items))
	if start > 0 {
		lines = append(lines, termrender.Dim("  ↑ more"))
	}
	for i := start; i < end; i++ {
		s := items[i]
		label := clipVisible(sessionLabel(s), width)
		if s.Current {
			label += " " + termrender.Dim("(active)")
		}
		row := rowLine(i == p.sel, i+1, "", label, s.Current)
		if s.Unread {
			row = markedRowLine(i == p.sel, i+1, unreadMark, label, s.Current)
		}
		lines = append(lines, row)
		if !s.Modified.IsZero() {
			lines = append(lines, termrender.Dim("     "+s.Modified.Local().Format("2006-01-02 15:04")))
		}
	}
	if end < len(items) {
		lines = append(lines, termrender.Dim("  ↓ more"))
	}
	if p.arming != "" {
		for _, s := range items {
			if s.Path == p.arming {
				room := max(width-termrender.VisibleWidth(fmt.Sprintf(i18n.M.ResumeDeleteAskFmt, "")), 1)
				lines = append(lines, termrender.Accent(clipVisible(fmt.Sprintf(i18n.M.ResumeDeleteAskFmt, clipVisible(sessionLabel(s), room)), width)))
			}
		}
	}
	if p.notice != "" {
		lines = append(lines, termrender.Accent(p.notice))
	}
	lines = append(lines, termrender.Dim(i18n.M.ResumePickFilter+" · "+i18n.M.ResumePickHint))
	return panel(lines, m.width, accentEdge)
}

// ContextWindow is the filled/limit gauge plus the continuity policy the
// kernel has for this session. Used by the terminal client to decide whether
// an idle session should rollover to a fresh window after a turn.
type ContextWindow struct {
	Used         int    `json:"used"`
	Window       int    `json:"window"`
	CompactAt    int    `json:"compact_at"`
	RolloverMode string `json:"rollover_mode"`
	RolloverAt   int    `json:"rollover_at"`
}

// Context reads the server's context gauge and rollover policy.
func (c *Client) Context(ctx context.Context) (ContextWindow, error) {
	var out ContextWindow
	err := c.do(ctx, http.MethodGet, "/context", nil, &out)
	return out, err
}

// Rollover asks the server to continue this conversation in a fresh window.
// automatic=true lets the server enforce its own mode/threshold and leaves a
// busy or below-threshold session alone.
func (c *Client) Rollover(ctx context.Context, automatic bool) (string, error) {
	var out struct {
		Path string `json:"path"`
	}
	if err := c.do(ctx, http.MethodPost, "/session/rollover", map[string]bool{"automatic": automatic}, &out); err != nil {
		return "", err
	}
	return out.Path, nil
}

type autoRolloverMsg struct {
	path string
	err  error
}

// maybeAutoRollover runs after a top-level turn finishes. It only acts when the
// session is configured for automatic rollover and the host's own threshold
// (which already clamps to the compaction boundary) has been reached; the
// kernel still refuses a busy rotation and returns an empty path.
func (m *model) maybeAutoRollover() tea.Cmd {
	return func() tea.Msg {
		cw, err := m.client.Context(m.ctx)
		if err != nil || cw.RolloverMode != "auto" || cw.RolloverAt <= 0 || cw.Used < cw.RolloverAt {
			return nil
		}
		path, err := m.client.Rollover(m.ctx, true)
		if err != nil {
			return autoRolloverMsg{err: err}
		}
		if path == "" {
			return nil
		}
		if err := m.client.Resume(m.ctx, path); err != nil {
			return autoRolloverMsg{path: path, err: err}
		}
		return autoRolloverMsg{path: path}
	}
}

// onAutoRollover switches the screen to the continuation the kernel created.
func (m *model) onAutoRollover(msg autoRolloverMsg) tea.Cmd {
	if msg.err != nil {
		m.tr.AddNotice("warn", "rollover: "+msg.err.Error())
		return m.commit()
	}
	if msg.path == "" {
		return nil
	}
	return m.onResumed(resumedMsg{})
}

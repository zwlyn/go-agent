package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

type axValue struct {
	Value any `json:"value"`
}
type axNode struct {
	ID         string   `json:"nodeId"`
	Backend    int      `json:"backendDOMNodeId"`
	Ignored    bool     `json:"ignored"`
	Role       axValue  `json:"role"`
	Name       axValue  `json:"name"`
	Children   []string `json:"childIds"`
	Properties []struct {
		Name  string  `json:"name"`
		Value axValue `json:"value"`
	} `json:"properties"`
}
type axTree struct {
	Nodes []axNode `json:"nodes"`
}
type browserRef struct {
	Backend    int
	Role, Name string
	Editable   bool
	State      string
}

func axString(v axValue) string {
	s, _ := v.Value.(string)
	return strings.Join(strings.Fields(s), " ")
}
func axFlag(n axNode, k string) bool {
	for _, p := range n.Properties {
		if p.Name == k {
			switch v := p.Value.Value.(type) {
			case bool:
				return v
			case string:
				return v != "" && v != "false"
			default:
				return v != nil
			}
		}
	}
	return false
}

// Only non-secret accessibility state, never value or editable contents.
func axControlState(n axNode) string {
	var parts []string
	for _, key := range []string{"checked", "selected", "expanded", "pressed", "required", "readonly"} {
		for _, p := range n.Properties {
			if p.Name != key {
				continue
			}
			switch v := p.Value.Value.(type) {
			case bool:
				parts = append(parts, fmt.Sprintf("%s=%t", key, v))
			case string:
				if v == "true" || v == "false" || v == "mixed" {
					parts = append(parts, key+"="+v)
				}
			}
			break
		}
	}
	return strings.Join(parts, " ")
}
func axControl(role string) bool {
	switch role {
	case "button", "link", "textbox", "searchbox", "combobox", "listbox", "checkbox", "radio", "option", "switch", "tab", "menuitem", "menuitemcheckbox", "menuitemradio", "slider", "spinbutton", "treeitem":
		return true
	}
	return false
}
func axEditable(n axNode) bool {
	r := axString(n.Role)
	return r == "textbox" || r == "searchbox" || r == "spinbutton" || axFlag(n, "editable")
}
func axClip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// Traverse from the root and never walk editable descendants or print AX values.
// Only references from this exact snapshot may be acted upon.
func axSnapshot(tree axTree, prefix string) (string, map[string]browserRef) {
	return axSnapshotPage(tree, prefix, browserAction{})
}
func axSnapshotPage(tree axTree, prefix string, filter browserAction) (string, map[string]browserRef) {
	refs := map[string]browserRef{}
	if len(tree.Nodes) == 0 {
		return "Empty accessibility tree", refs
	}
	index := map[string]axNode{}
	for _, n := range tree.Nodes {
		index[n.ID] = n
	}
	todo := []string{tree.Nodes[0].ID}
	seen := map[string]bool{}
	seenBackend := map[int]bool{}
	var out strings.Builder
	count := 0
	matched := 0
	offset := filter.Offset
	if offset < 1 {
		offset = 1
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	truncated := false
	for len(todo) > 0 {
		last := len(todo) - 1
		id := todo[last]
		todo = todo[:last]
		if seen[id] {
			continue
		}
		seen[id] = true
		n, ok := index[id]
		if !ok {
			continue
		}
		r, name := axString(n.Role), axString(n.Name)
		editable := axEditable(n)
		control := !n.Ignored && n.Backend > 0 && (editable || axControl(r) || axFlag(n, "focusable")) && r != "RootWebArea" && !seenBackend[n.Backend]
		if (control || (!filter.Interactive && !n.Ignored && name != "" && (r == "heading" || r == "StaticText" || r == "alert" || r == "status" || r == "dialog" || r == "RootWebArea"))) && (query == "" || strings.Contains(strings.ToLower(r+" "+name), query)) {
			matched++
			if matched >= offset {
				if count >= 200 || out.Len() > 12000 {
					truncated = true
					break
				}
				label := r + " " + fmt.Sprintf("%q", axClip(name, 200))
				if control && !axFlag(n, "disabled") {
					ref := fmt.Sprintf("%s-%d", prefix, len(refs)+1)
					state := axControlState(n)
					refs[ref] = browserRef{n.Backend, r, name, editable, state}
					if state != "" {
						label += " [" + state + "]"
					}
					seenBackend[n.Backend] = true
					label = ref + " " + label
					if editable {
						label += " [editable; value omitted]"
					}
				}
				if axFlag(n, "disabled") {
					label += " [disabled]"
				}
				out.WriteString(label + "\n")
				count++
			}
			if control {
				seenBackend[n.Backend] = true
			}
		}
		if !editable {
			for i := len(n.Children) - 1; i >= 0; i-- {
				todo = append(todo, n.Children[i])
			}
		}
	}
	if truncated {
		out.WriteString(fmt.Sprintf("[snapshot truncated; next_offset=%d, keep query/interactive_only unchanged]\n", matched))
	}
	if count == 0 {
		out.WriteString("[no matching accessibility items at this offset]\n")
	}
	return out.String(), refs
}

type browserPage struct {
	URL, Title string
	Epoch      uint64
	Loading    bool
	Failed     bool
}
type browserBackend interface {
	CDP(context.Context, string, any) (json.RawMessage, error)
	Page(context.Context) (browserPage, error)
}
type browserAutomation struct {
	backend browserBackend
	refs    map[string]browserRef
	page    browserPage
	bridge  string
	filter  browserAction
}

func (b *browserAutomation) ready(ctx context.Context) (browserPage, error) {
	for {
		p, e := b.backend.Page(ctx)
		if e != nil {
			return p, e
		}
		if !p.Loading {
			if p.Failed {
				return p, errors.New("页面导航失败；检查地址或证书")
			}
			if _, e = browserAddress(p.URL, b.bridge); e == nil {
				return p, nil
			}
		}
		select {
		case <-ctx.Done():
			return p, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
func (b *browserAutomation) cdp(ctx context.Context, method string, args any, out any) error {
	raw, e := b.backend.CDP(ctx, method, args)
	if e != nil {
		return e
	}
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if e = json.Unmarshal(raw, &envelope); e != nil {
		return e
	}
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		return errors.New("CDP 返回错误: " + axClip(string(envelope.Error), 500))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}
func (b *browserAutomation) ax(ctx context.Context) (axTree, error) {
	var tree axTree
	e := b.cdp(ctx, "Accessibility.getFullAXTree", map[string]any{}, &tree)
	return tree, e
}
func (b *browserAutomation) unchanged(ctx context.Context, p browserPage) error {
	cur, e := b.backend.Page(ctx)
	if e != nil {
		return e
	}
	if cur.Loading || cur.Failed || cur.Epoch != p.Epoch || cur.URL != p.URL {
		return errors.New("页面已变化，请重新 snapshot")
	}
	return nil
}

// Resolve a backend node in a separate JS world. The function is fixed and never
// accepts model-authored script. It verifies real DOM type, focus and hit target.
const browserElementCheck = `function(){const e=this,d=e.ownerDocument;if(d!==document||!e.isConnected||e.nodeType!==1)return {ok:false};const r=e.getBoundingClientRect(),s=getComputedStyle(e);const l=Math.max(0,r.left),t=Math.max(0,r.top),rr=Math.min(innerWidth,r.right),bb=Math.min(innerHeight,r.bottom),x=(l+rr)/2,y=(t+bb)/2;const hit=d.elementFromPoint(x,y);const tag=e.tagName,type=(e.type||'').toLowerCase();return {ok:!!hit&&(hit===e||e.contains(hit))&&rr>l&&bb>t&&s.visibility==='visible'&&s.display!=='none'&&!e.disabled&&e.getAttribute('aria-disabled')!=='true',x,y,focused:d.activeElement===e,fillable:!e.readOnly&&(tag==='TEXTAREA'||(tag==='INPUT'&&['text','search','email','tel','url','number'].includes(type)))}}`

type elementCheck struct {
	OK       bool    `json:"ok"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Focused  bool    `json:"focused"`
	Fillable bool    `json:"fillable"`
}

func (b *browserAutomation) checkElement(ctx context.Context, ref browserRef) (string, elementCheck, error) {
	var ft struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	var world struct {
		ID int `json:"executionContextId"`
	}
	var resolved struct {
		Object struct {
			ID string `json:"objectId"`
		} `json:"object"`
	}
	var result elementCheck
	if e := b.cdp(ctx, "Page.getFrameTree", map[string]any{}, &ft); e != nil {
		return "", result, e
	}
	if ft.FrameTree.Frame.ID == "" {
		return "", result, errors.New("未找到顶层页面")
	}
	if e := b.cdp(ctx, "Page.createIsolatedWorld", map[string]any{"frameId": ft.FrameTree.Frame.ID, "worldName": "StudioBrowserChecks"}, &world); e != nil {
		return "", result, e
	}
	if e := b.cdp(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": ref.Backend, "executionContextId": world.ID}, &resolved); e != nil {
		return "", result, e
	}
	if resolved.Object.ID == "" {
		return "", result, errors.New("元素不再存在")
	}
	result, e := b.inspect(ctx, resolved.Object.ID)
	return resolved.Object.ID, result, e
}
func (b *browserAutomation) inspect(ctx context.Context, id string) (elementCheck, error) {
	var r struct {
		Result struct {
			Value elementCheck `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	e := b.cdp(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": id, "functionDeclaration": browserElementCheck, "returnByValue": true}, &r)
	if e == nil && len(r.Exception) > 0 && string(r.Exception) != "null" {
		e = errors.New("无法检查元素状态")
	}
	return r.Result.Value, e
}
func (b *browserAutomation) key(ctx context.Context, kind, key, code string, v, mods int) error {
	return b.cdp(ctx, "Input.dispatchKeyEvent", map[string]any{"type": kind, "key": key, "code": code, "windowsVirtualKeyCode": v, "modifiers": mods}, nil)
}
func (b *browserAutomation) action(ctx context.Context, a browserAction) (r browserReply) {
	errReply := func(e error) browserReply { r.Error = e.Error(); return r }
	if a.Action == "console" || a.Action == "network" {
		d, ok := b.backend.(browserDiagnosticBackend)
		if !ok {
			return errReply(errors.New("浏览器诊断不可用"))
		}
		var e error
		r.Text, e = d.Diagnostics(a)
		if e != nil {
			return errReply(e)
		}
		return r
	}
	if a.Action == "wait" {
		b.refs = nil
		v, e := b.wait(ctx, a)
		if e != nil {
			v.Error = e.Error()
		}
		return v
	}
	p, e := b.ready(ctx)
	if a.Action == "status" && p.Failed && ctx.Err() == nil {
		r.URL, r.Title = p.URL, p.Title
		r.Text = "Browser opened but initial navigation failed. Inspect console/network or navigate again; do not claim page loaded."
		return r
	}
	if e != nil { // permit recovery navigation on a failed initial page
		if a.Action != "navigate" && a.Action != "reload" && a.Action != "back" && a.Action != "forward" {
			return errReply(e)
		}
	}
	r.URL, r.Title = p.URL, p.Title
	if a.Action == "status" {
		r.Text = "Browser ready. Take a snapshot before interacting."
		return r
	}
	switch a.Action {
	case "snapshot":
		b.refs = nil
		tree, e := b.ax(ctx)
		if e != nil {
			return errReply(e)
		}
		if e = b.unchanged(ctx, p); e != nil {
			return errReply(e)
		}
		r.Text, b.refs = axSnapshotPage(tree, "e"+uid()[:8], a)
		b.filter = a
		b.page = p
		return r
	case "navigate", "back", "forward", "reload":
		b.refs = nil
		if a.Action == "navigate" {
			addr, e := browserAddress(a.URL, b.bridge)
			if e != nil {
				return errReply(e)
			}
			var v struct {
				ErrorText string `json:"errorText"`
			}
			if e = b.cdp(ctx, "Page.navigate", map[string]any{"url": addr}, &v); e != nil {
				return errReply(e)
			}
			if v.ErrorText != "" {
				return errReply(errors.New(v.ErrorText))
			}
		}
		if a.Action == "reload" {
			if e = b.cdp(ctx, "Page.reload", map[string]any{}, nil); e != nil {
				return errReply(e)
			}
		}
		if a.Action == "back" || a.Action == "forward" {
			var h struct {
				Current int `json:"currentIndex"`
				Entries []struct {
					ID  int    `json:"id"`
					URL string `json:"url"`
				} `json:"entries"`
			}
			if e = b.cdp(ctx, "Page.getNavigationHistory", map[string]any{}, &h); e != nil {
				return errReply(e)
			}
			i := h.Current - 1
			if a.Action == "forward" {
				i = h.Current + 1
			}
			if i < 0 || i >= len(h.Entries) {
				return errReply(errors.New("没有对应历史页面"))
			}
			if _, e = browserAddress(h.Entries[i].URL, b.bridge); e != nil {
				return errReply(e)
			}
			if e = b.cdp(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[i].ID}, nil); e != nil {
				return errReply(e)
			}
		}
		// NavigationStarting can be dispatched after the CDP acknowledgement.
		select {
		case <-ctx.Done():
			return errReply(ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
		old := p
		for {
			p, e = b.ready(ctx)
			if e != nil {
				return errReply(e)
			}
			if p.Epoch != old.Epoch || p.URL != old.URL || (a.Action == "navigate" && p.URL == a.URL) {
				break
			}
			select {
			case <-ctx.Done():
				return errReply(ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
		r.URL, r.Title = p.URL, p.Title
		r.Text = "导航完成；请重新 snapshot。"
		return r
	case "screenshot":
		var v struct {
			Data string `json:"data"`
		}
		args := map[string]any{"format": "jpeg", "quality": 75, "captureBeyondViewport": false, "fromSurface": true}
		if a.FullPage {
			var metrics struct {
				Content struct{ X, Y, Width, Height float64 } `json:"cssContentSize"`
			}
			if e = b.cdp(ctx, "Page.getLayoutMetrics", map[string]any{}, &metrics); e != nil {
				return errReply(e)
			}
			clip, e := browserFullPageClip(metrics.Content.X, metrics.Content.Y, metrics.Content.Width, metrics.Content.Height)
			if e != nil {
				return errReply(e)
			}
			if e = b.unchanged(ctx, p); e != nil {
				return errReply(e)
			}
			args["clip"] = clip
			args["captureBeyondViewport"] = true
		}
		if e = b.cdp(ctx, "Page.captureScreenshot", args, &v); e != nil {
			return errReply(e)
		}
		if e = b.unchanged(ctx, p); e != nil {
			return errReply(e)
		}
		if len(v.Data) > 2800000 || len(v.Data) == 0 {
			return errReply(errors.New("截图过大或为空；请缩小浏览器窗口后再试"))
		}
		r.Image = v.Data
		return r
	case "scroll":
		b.refs = nil
		var layout struct {
			CSS struct {
				W float64 `json:"clientWidth"`
				H float64 `json:"clientHeight"`
			} `json:"cssVisualViewport"`
		}
		if e = b.cdp(ctx, "Page.getLayoutMetrics", map[string]any{}, &layout); e != nil {
			return errReply(e)
		}
		if layout.CSS.W <= 0 || layout.CSS.H <= 0 {
			return errReply(errors.New("无法确定视口"))
		}
		if e = b.unchanged(ctx, p); e != nil {
			return errReply(e)
		}
		if e = b.cdp(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": layout.CSS.W / 2, "y": layout.CSS.H / 2, "deltaX": 0, "deltaY": a.Delta}, nil); e != nil {
			return errReply(e)
		}
		r.Text = "滚动事件已发送；重新 snapshot 检查。"
		return r
	case "click", "fill":
		ref, ok := b.refs[a.Ref]
		if !ok {
			return errReply(errors.New("元素引用过期或不存在，请重新 snapshot"))
		}
		b.refs = nil
		if e = b.unchanged(ctx, b.page); e != nil {
			return errReply(e)
		}
		tree, e := b.ax(ctx)
		if e != nil {
			return errReply(e)
		}
		_, fresh := axSnapshotPage(tree, "check", b.filter)
		found := false
		for _, v := range fresh {
			if v == ref {
				found = true
				break
			}
		}
		if !found {
			return errReply(errors.New("元素已改变，请重新 snapshot"))
		}
		if e = b.cdp(ctx, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": ref.Backend}, nil); e != nil {
			return errReply(e)
		}
		obj, info, e := b.checkElement(ctx, ref)
		if obj != "" {
			defer b.cdp(ctx, "Runtime.releaseObject", map[string]any{"objectId": obj}, nil)
		}
		if e != nil {
			return errReply(e)
		}
		if !info.OK || math.IsNaN(info.X) || math.IsNaN(info.Y) {
			return errReply(errors.New("元素不可见、被遮挡或不可交互"))
		}
		if e = b.unchanged(ctx, b.page); e != nil {
			return errReply(e)
		}
		if a.Action == "click" {
			for _, kind := range []string{"mousePressed", "mouseReleased"} {
				buttons := 0
				if kind == "mousePressed" {
					buttons = 1
				}
				if e = b.cdp(ctx, "Input.dispatchMouseEvent", map[string]any{"type": kind, "x": info.X, "y": info.Y, "button": "left", "buttons": buttons, "clickCount": 1}, nil); e != nil {
					return errReply(e)
				}
			}
			r.Text = "点击事件已发送；重新 snapshot 验证实际结果。"
			return r
		}
		if !ref.Editable || !info.Fillable {
			return errReply(errors.New("仅支持普通文本输入框；密码、文件上传和其他控件不开放"))
		}
		if e = b.cdp(ctx, "DOM.focus", map[string]any{"backendNodeId": ref.Backend}, nil); e != nil {
			return errReply(e)
		}
		info, e = b.inspect(ctx, obj)
		if e != nil || !info.Focused || !info.Fillable || !info.OK {
			return errReply(errors.New("输入框焦点已变化"))
		}
		if e = b.unchanged(ctx, b.page); e != nil {
			return errReply(e)
		}
		if e = b.key(ctx, "rawKeyDown", "a", "KeyA", 65, 2); e != nil {
			return errReply(e)
		}
		if e = b.key(ctx, "keyUp", "a", "KeyA", 65, 2); e != nil {
			return errReply(e)
		}
		if e = b.unchanged(ctx, b.page); e != nil {
			return errReply(e)
		}
		info, e = b.inspect(ctx, obj)
		if e != nil || !info.Focused || !info.Fillable {
			return errReply(errors.New("输入框焦点已变化"))
		}
		if a.Text == "" {
			if e = b.key(ctx, "rawKeyDown", "Backspace", "Backspace", 8, 0); e == nil {
				e = b.key(ctx, "keyUp", "Backspace", "Backspace", 8, 0)
			}
		} else {
			e = b.cdp(ctx, "Input.insertText", map[string]any{"text": a.Text}, nil)
		}
		if e != nil {
			return errReply(e)
		}
		r.Text = "输入事件已发送；重新 snapshot 验证页面状态（字段值默认隐藏）。"
		return r
	}
	return errReply(errors.New("unknown browser operation"))
}

// Bound both the original compositor surface and the scaled image. The parent
// independently validates actual JPEG bytes/dimensions before model transfer.
func browserFullPageClip(x, y, w, h float64) (map[string]any, error) {
	for _, v := range []float64{x, y, w, h} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("无效页面尺寸")
		}
	}
	if w < 1 || h < 1 || w > 16384 || h > 16384 || w*h > 16000000 || math.Abs(x) > 16384 || math.Abs(y) > 16384 {
		return nil, errors.New("整页尺寸过大；请使用可见页面截图或分段滚动截图")
	}
	scale := math.Min(1, math.Min(4096/math.Max(w, h), math.Sqrt(4000000/(w*h))))
	return map[string]any{"x": x, "y": y, "width": w, "height": h, "scale": scale}, nil
}

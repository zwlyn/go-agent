package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"opencode-studio/internal/storage"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type Project struct {
	ID        string `json:"id"`
	Directory string `json:"directory"`
	Name      string `json:"name"`
	Pinned    bool   `json:"pinned"`
	Hidden    bool   `json:"hidden"`
	LastUsed  int64  `json:"lastUsed,omitempty"`
}
type UILayout struct {
	SidebarWidth   int  `json:"sidebarWidth"`
	WorkspaceWidth int  `json:"workspaceWidth"`
	SidebarOpen    bool `json:"sidebarOpen"`
	WorkspaceOpen  bool `json:"workspaceOpen"`
}

func defaultUILayout() UILayout { return UILayout{244, 330, true, false} }

type Preferences struct {
	Layout              *UILayout `json:"layout,omitempty"`
	NetworkTools        *bool     `json:"networkTools,omitempty"`
	Theme               string    `json:"theme"`
	FontSize            int       `json:"fontSize"`
	DefaultMode         string    `json:"defaultMode"`
	IncludeIgnored      bool      `json:"includeIgnored"`
	AdaptiveTools       *bool     `json:"adaptiveTools,omitempty"`
	CacheFriendlyPrompt *bool     `json:"cacheFriendlyPrompt,omitempty"`
	CompactionAuto      *bool     `json:"compactionAuto,omitempty"`
	CompactionKeep      int       `json:"compactionKeep,omitempty"`
	CompactionBuffer    int       `json:"compactionBuffer,omitempty"`
}

func projectKey(dir string) string {
	dir = filepath.Clean(dir)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return dir
}
func (c *Core) loadManagement() error {
	c.projects = map[string]Project{}
	c.preferences = Preferences{Theme: "system", FontSize: 14, DefaultMode: modeAsk}
	for _, x := range []struct {
		path string
		v    any
	}{{"projects.json", &c.projects}, {"preferences.json", &c.preferences}} {
		b, e := os.ReadFile(filepath.Join(c.root, x.path))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return e
		}
		if e = json.Unmarshal(b, x.v); e != nil {
			return e
		}
	}
	if c.projects == nil {
		c.projects = map[string]Project{}
	}
	for _, s := range c.sessions {
		c.ensureProject(s.Location.Directory, false)
	}
	return c.saveProjects()
}
func (c *Core) ensureProject(dir string, reveal bool) Project {
	id := projectKey(dir)
	p, yes := c.projects[id]
	if !yes {
		p = Project{ID: uid(), Directory: dir, Name: filepath.Base(dir)}
	}
	if reveal {
		p.Hidden = false
	}
	c.projects[id] = p
	return p
}
func (c *Core) saveProjects() error {
	return storage.WriteJSON(filepath.Join(c.root, "projects.json"), c.projects)
}
func (c *Core) projectByID(id string) (string, Project, bool) {
	for k, p := range c.projects {
		if p.ID == id {
			return k, p, true
		}
	}
	return "", Project{}, false
}
func (c *Core) projectRoute(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if p != "/api/projects" && !strings.HasPrefix(p, "/api/projects/") && p != "/api/preferences" && p != "/api/preferences/layout" {
		return false
	}
	bad := func(e error) { fail(w, 400, e.Error()) }
	if p == "/api/preferences/layout" {
		switch r.Method {
		case "GET":
			v := defaultUILayout()
			if c.preferences.Layout != nil {
				v = *c.preferences.Layout
			}
			ok(w, v)
		case "POST":
			var v UILayout
			if e := decode(w, r, &v); e != nil {
				bad(e)
				return true
			}
			if v.SidebarWidth < 180 || v.SidebarWidth > 380 || v.WorkspaceWidth < 240 || v.WorkspaceWidth > 600 {
				fail(w, 400, "无效的界面宽度")
				return true
			}
			next := c.preferences
			next.Layout = &v
			if e := storage.WriteJSON(filepath.Join(c.root, "preferences.json"), next); e != nil {
				bad(e)
				return true
			}
			c.preferences = next
			ok(w, v)
		default:
			fail(w, 405, "不支持的操作")
		}
		return true
	}
	if p == "/api/preferences" {
		if r.Method == "GET" {
			ok(w, c.preferences)
			return true
		}
		if r.Method == "POST" {
			var v Preferences
			if e := decode(w, r, &v); e != nil {
				bad(e)
				return true
			}
			if (v.Theme != "system" && v.Theme != "light" && v.Theme != "dark") || v.FontSize < 12 || v.FontSize > 20 || !validMode(v.DefaultMode) || v.DefaultMode == modeFull {
				fail(w, 400, "无效设置；全权执行不能设为默认")
				return true
			}
			if v.CompactionKeep < 0 || v.CompactionKeep > 100000 || v.CompactionBuffer < 0 || v.CompactionBuffer > 50 || (v.CompactionBuffer > 0 && v.CompactionBuffer < 5) {
				fail(w, 400, "压缩保留量须为0至100000，缓冲比例须为5至50（0使用默认）")
				return true
			}
			v.Layout = c.preferences.Layout // Layout has its own validated endpoint.
			if e := storage.WriteJSON(filepath.Join(c.root, "preferences.json"), v); e != nil {
				bad(e)
				return true
			}
			c.preferences = v
			ok(w, v)
			return true
		}
	}
	if p == "/api/projects" {
		if r.Method == "GET" {
			out := []Project{}
			recent := map[string]int64{}
			for _, s := range c.sessions {
				key := projectKey(s.Location.Directory)
				if s.Time.Updated > recent[key] {
					recent[key] = s.Time.Updated
				}
			}
			for key, p := range c.projects {
				p.LastUsed = recent[key]
				out = append(out, p)
			}
			sort.Slice(out, func(i, j int) bool {
				if out[i].Pinned != out[j].Pinned {
					return out[i].Pinned
				}
				if out[i].LastUsed != out[j].LastUsed {
					return out[i].LastUsed > out[j].LastUsed
				}
				return out[i].Name < out[j].Name
			})
			ok(w, out)
			return true
		}
		if r.Method == "POST" {
			var v struct{ Directory string }
			if e := decode(w, r, &v); e != nil {
				bad(e)
				return true
			}
			dir, e := checkedDirectory(v.Directory)
			if e != nil {
				bad(e)
				return true
			}
			key := projectKey(dir)
			old, had := c.projects[key]
			p := c.ensureProject(dir, true)
			if e = c.saveProjects(); e != nil {
				if had {
					c.projects[key] = old
				} else {
					delete(c.projects, key)
				}
				bad(e)
				return true
			}
			ok(w, p)
			return true
		}
	}
	seg := strings.Split(strings.TrimPrefix(p, "/api/projects/"), "/")
	key, v, found := c.projectByID(seg[0])
	if !found {
		fail(w, 404, "项目不存在")
		return true
	}
	if len(seg) == 2 && seg[1] == "reveal" && r.Method == "POST" {
		dir, e := checkedDirectory(v.Directory)
		if e == nil {
			e = openLocalFolder(dir)
		}
		if e != nil {
			bad(e)
		} else {
			ok(w, true)
		}
		return true
	}
	if len(seg) == 2 && seg[1] == "archive" && r.Method == "POST" {
		for _, s := range c.sessions {
			if projectKey(s.Location.Directory) == key && (c.active[s.ID] != nil || c.jobBusy(s.ID) || len(s.Queue) > 0) {
				fail(w, 409, "项目存在运行中或排队任务")
				return true
			}
		}
		n := 0
		for _, s := range c.sessions {
			if projectKey(s.Location.Directory) == key && s.Time.Archived == 0 {
				old := s.Time
				s.Time.Archived = time.Now().UnixMilli()
				if e := c.save(s); e != nil {
					s.Time = old
					fail(w, 500, fmt.Sprintf("已归档 %d 个；后续保存失败：%v", n, e))
					return true
				}
				n++
			}
		}
		ok(w, n)
		return true
	}
	if len(seg) == 1 && r.Method == "PATCH" {
		var q struct {
			Name           *string
			Pinned, Hidden *bool
		}
		if e := decode(w, r, &q); e != nil {
			bad(e)
			return true
		}
		old := v
		if q.Name != nil {
			n := strings.TrimSpace(*q.Name)
			if n == "" || len(n) > 300 {
				fail(w, 400, "项目名称无效")
				return true
			}
			v.Name = n
		}
		if q.Pinned != nil {
			v.Pinned = *q.Pinned
		}
		if q.Hidden != nil {
			v.Hidden = *q.Hidden
		}
		c.projects[key] = v
		if e := c.saveProjects(); e != nil {
			c.projects[key] = old
			bad(e)
			return true
		}
		ok(w, v)
		return true
	}
	fail(w, 405, "不支持该操作")
	return true
}
func openLocalFolder(dir string) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("explorer.exe", dir)
	} else if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", dir)
	} else {
		cmd = exec.Command("xdg-open", dir)
	}
	if e := cmd.Start(); e != nil {
		return e
	}
	go cmd.Wait()
	return nil
}
func (c *Core) sessionManage(w http.ResponseWriter, r *http.Request, s *Session, action string) bool {
	if action == "metadata" && r.Method == "PATCH" {
		var q struct{ Pinned, Unread *bool }
		if e := decode(w, r, &q); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		oldPin, oldUnread, oldTime := s.Pinned, s.Unread, s.Time
		if q.Pinned != nil {
			s.Pinned = *q.Pinned
		}
		if q.Unread != nil {
			s.Unread = *q.Unread
		}
		if e := c.save(s); e != nil {
			s.Pinned, s.Unread, s.Time = oldPin, oldUnread, oldTime
			fail(w, 500, e.Error())
			return true
		}
		ok(w, summary(s))
		return true
	}
	if action == "move" && r.Method == "POST" {
		if c.active[s.ID] != nil || len(s.Queue) > 0 {
			fail(w, 409, "请先停止任务并清空队列")
			return true
		}
		var q struct {
			ProjectID string
			Confirm   bool
		}
		if e := decode(w, r, &q); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		_, p, yes := c.projectByID(q.ProjectID)
		if !yes || p.Hidden || !q.Confirm {
			fail(w, 400, "请选择可见项目并确认跨工作区移动")
			return true
		}
		dir, e := checkedDirectory(p.Directory)
		if e != nil {
			fail(w, 400, e.Error())
			return true
		}
		old := *s
		s.Location.Directory = dir
		if s.Task != nil {
			s.Task = s.Task.Clone()
			s.Task.Epoch++
		}
		s.Changes = []Diff{}
		s.Budget = ContextBudget{}
		s.Tokens = 0
		s.PermissionMode = modeAsk
		if e := c.save(s); e != nil {
			*s = old
			fail(w, 500, e.Error())
			return true
		}
		ok(w, summary(s))
		return true
	}
	if action == "" && r.Method == "DELETE" {
		if c.active[s.ID] != nil || len(s.Queue) > 0 {
			fail(w, 409, "请先停止任务并清空队列")
			return true
		}
		if r.URL.Query().Get("confirm") != "true" {
			fail(w, 400, "必须确认永久删除")
			return true
		}
		if e := c.sessionStore.Delete(s.ID); e != nil {
			fail(w, 500, e.Error())
			return true
		}
		if c.browserManager != nil {
			c.browserManager.closeOwner(s.ID)
		}
		delete(c.sessions, s.ID)
		for tid, t := range c.terminals {
			if t.Owner == s.ID {
				delete(c.terminals, tid)
			}
		}
		if e := c.jobs.DeleteOwner(s.ID); e != nil {
			studioLog("job cleanup failed: %v", e)
		}
		if validLogID(s.ID) {
			if e := os.RemoveAll(c.logDir(s.ID)); e != nil {
				studioLog("tool log cleanup failed: %v", e)
			}
		}
		ok(w, true)
		return true
	}
	return false
}

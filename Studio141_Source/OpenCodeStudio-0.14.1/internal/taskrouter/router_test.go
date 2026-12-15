package taskrouter

import "testing"

func TestChoose(t *testing.T) {
	for _, v := range []struct {
		q    string
		r, c bool
		n    int
		want string
	}{
		{"你好", false, false, 64, "normal"}, {"fix service", false, false, 64, "goal"}, {"先规划再执行", false, false, 64, "planned"}, {"plan and execute", false, false, 4, "goal"}, {"先规划再执行", true, false, 64, "normal"}, {"hi", true, true, 64, "goal"}, {"hello", false, true, 64, "goal"}, {"plan and execute", false, true, 64, "planned"}, {"请先给我一个方案，不要执行", true, false, 64, "normal"}, {"你好，请修复 bug", false, false, 64, "goal"}} {
		if d := Choose(v.q, v.r, v.c, v.n); d.Mode != v.want || d.Reason == "" {
			t.Errorf("%q: %+v", v.q, d)
		}
	}
}

package main

import (
	"bytes"
	"regexp"
	"testing"
)

func TestFrontendBindingsAndPermissionControl(t *testing.T) {
	h, e := assets.ReadFile("web/index.html")
	if e != nil {
		t.Fatal(e)
	}
	js, e := assets.ReadFile("web/app.js")
	if e != nil {
		t.Fatal(e)
	}
	management, e := assets.ReadFile("web/management.js")
	if e != nil {
		t.Fatal(e)
	}
	js = append(js, management...)
	workspace, e := assets.ReadFile("web/workspace.js")
	if e != nil {
		t.Fatal(e)
	}
	js = append(js, workspace...)
	for _, name := range []string{"web/markdown.js", "web/message_actions.js", "web/extensions.js", "web/workbench.js", "web/studio-tools.js", "web/terminal-browser.js", "web/terminal-vt.js"} {
		b, e := assets.ReadFile(name)
		if e != nil {
			t.Fatal(e)
		}
		js = append(js, b...)
	}
	ids := map[string]bool{}
	for _, x := range regexp.MustCompile(`\bid="([A-Za-z0-9_-]+)"`).FindAllSubmatch(h, -1) {
		id := string(x[1])
		if ids[id] {
			t.Fatal("duplicate HTML ID", id)
		}
		ids[id] = true
	}
	for _, x := range regexp.MustCompile(`\$\('([A-Za-z0-9_-]+)'\)`).FindAllSubmatch(js, -1) {
		if !ids[string(x[1])] {
			t.Fatal("unbound DOM ID", string(x[1]))
		}
	}
	for _, x := range []string{`<select id="permissionMode"`, `value="ask"`, `value="plan"`, `id="projectContext"`, `id="todoPanel"`, `value="read_only"`, `value="workspace_edit"`, `value="full_access"`, `data-filter="approval"`, `id="browseTask"`, `id="browseProject"`, `id="recentProject"`, `id="useDefaultWorkspace"`} {
		if !bytes.Contains(h, []byte(x)) {
			t.Fatal("missing permission UI", x)
		}
	}
	for _, x := range []string{`$('permissionMode').onchange=`, `+'/mode'`, `+'/reply'`, `queued?'/inbox':'/prompt'`, `+'/inbox/resume'`, `path('/todos')`, `+'/project-context'`, `$('browseTask').onclick=`, `$('browseProject').onclick=`, `/api/directories/pick`, `/api/directories/check`, `/api/directories/default`} {
		if !bytes.Contains(js, []byte(x)) {
			t.Fatal("missing action binding", x)
		}
	}
}

func TestVisionSettingsBindings(t *testing.T) {
	page, _ := assets.ReadFile("web/index.html")
	js, _ := assets.ReadFile("web/app.js")
	for _, s := range []string{`id="configVision"`, `value="auto"`, `value="enabled"`, `value="text_only"`, `id="testVision"`} {
		if !bytes.Contains(page, []byte(s)) {
			t.Fatal("missing vision control", s)
		}
	}
	for _, s := range []string{`visionMode:$('configVision').value`, `$('configVision').value='enabled'`, `$('testVision').onclick=()=>probeModel(false,true)`, `testVision:vision`} {
		if !bytes.Contains(js, []byte(s)) {
			t.Fatal("missing vision binding", s)
		}
	}
}

func TestRuntimeFrontendBindings(t *testing.T) {
	h, _ := assets.ReadFile("web/index.html")
	js, _ := assets.ReadFile("web/app.js")
	for _, x := range []string{`id="runtimeSettings"`, `id="runtimeMode"`, `id="runtimeRounds"`, `id="runtimeMinutes"`, `id="runtimeCommand"`, `id="saveRuntime"`, `id="steer"`} {
		if !bytes.Contains(h, []byte(x)) {
			t.Fatal("missing runtime control", x)
		}
	}
	for _, x := range []string{`$('saveRuntime').onclick=`, `+'/runtime'`, `$('steer').onclick=()=>send(true)`, `'/inbox/steer'`, `session.retry.scheduled`, `session.steering.delivered`} {
		if !bytes.Contains(js, []byte(x)) {
			t.Fatal("missing runtime binding", x)
		}
	}
}

func TestProviderFrontendBindings(t *testing.T) {
	h, _ := assets.ReadFile("web/index.html")
	js, _ := assets.ReadFile("web/app.js")
	for _, x := range []string{`id="configProvider"`, `id="configEffort"`, `id="configMaxOutput"`, `value="anthropic_messages"`, `id="testTools"`, `id="applyModelMetadata"`} {
		if !bytes.Contains(h, []byte(x)) {
			t.Fatal("missing provider UI", x)
		}
	}
	for _, x := range []string{`/api/config/providers`, `$('configProvider').onchange=applyProviderPreset`, `$('applyModelMetadata').onclick=`, `$('testTools').onclick=()=>probeModel(false,false,true)`, `testTools:tools`, `r.metadata||{}`} {
		if !bytes.Contains(js, []byte(x)) {
			t.Fatal("missing provider action", x)
		}
	}
}

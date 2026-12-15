package main

import (
	"opencode-studio/internal/toolengine"
	"sync"
)

var registryOnce sync.Once
var registryValue *toolengine.Registry[toolScope, *Diff]

type studioEntry = toolengine.Entry[toolScope, *Diff]

func bindTool(d map[string]any, p toolengine.Policy, h studioHandler) studioEntry {
	return studioEntry{Definition: d, Policy: p, Run: h}
}

// Compose feature-owned tool entries once. Schema, policy, and execution binding
// live together; catalog projection no longer maintains parallel tool-name lists.
func studioRegistry() *toolengine.Registry[toolScope, *Diff] {
	registryOnce.Do(func() {
		entries := baseEntries()
        entries = append(entries, bindTool(repoMapDefinition(), toolengine.Policy{ReadOnly: true, CodeMap: true, MinWindow: 8192}, handleRepoMap))
		entries = append(entries, bindTool(toolLogDefinition(), toolengine.Policy{ReadOnly: true, MinWindow: 8192}, handleLog))
		entries = append(entries, basicEntries()...)
		entries = append(entries, jobEntries()...)
		entries = append(entries, worktreeEntries()...)
		entries = append(entries, networkEntries()...)
		entries = append(entries, bindTool(rangeEditDefinition(), toolengine.Policy{WorkspaceWrite: true, MinWindow: 8192}, handleRanges))
		entries = append(entries, terminalEntries()...)
		entries = append(entries, bindTool(historyReadDefinition(), toolengine.Policy{ReadOnly: true, History: true, MinWindow: 12288}, handleHistory))
		entries = append(entries, bindTool(browserDefinition(), toolengine.Policy{Browser: true, Network: true, MinWindow: 16384}, handleBrowser))
		var err error
		registryValue, err = toolengine.NewRegistry(entries, withExecutionEvidence)
		if err != nil {
			panic(err)
		}
	})
	return registryValue
}
func definitions() []map[string]any {
	return studioRegistry().Definitions(toolengine.Selection{BaseOnly: true, Tables: true})
}
func toolsForMode(mode string) []map[string]any {
	return studioRegistry().Definitions(toolengine.Selection{Mode: mode, BaseOnly: true, Tables: true})
}
func toolsForSession(mode string, hasTables bool) []map[string]any {
	return studioRegistry().Definitions(toolengine.Selection{Mode: mode, BaseOnly: true, Tables: hasTables})
}
func runtimeTools(mode string, hasTables bool, window int, netEnabled ...bool) []map[string]any {
	return studioRegistry().Definitions(toolengine.Selection{Mode: mode, Window: window, Tables: hasTables, Network: len(netEnabled) == 0 || netEnabled[0]})
}
func readTool(n string) bool  { p, ok := studioRegistry().Policy(n); return ok && p.ReadOnly }
func writeTool(n string) bool { p, ok := studioRegistry().Policy(n); return ok && p.WorkspaceWrite }

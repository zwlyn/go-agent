package main

import "opencode-studio/internal/toolengine"

func toolDef(name, desc string, fields map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": desc, "parameters": map[string]any{"type": "object", "properties": fields, "required": required, "additionalProperties": false}}}
}

var str = map[string]string{"type": "string"}

func baseEntries() []studioEntry {
	return []studioEntry{
		bindTool(todoDefinition(), toolengine.Policy{Base: true, PlanOnly: true}, handleTodo),
		bindTool(tableDefinition(), toolengine.Policy{Base: true, ReadOnly: true, Tables: true}, handleTable),
		bindTool(tableQueryDefinition(), toolengine.Policy{Base: true, ReadOnly: true, Tables: true}, handleQuery),
		bindTool(analysisDefinition(false), toolengine.Policy{Base: true, ReadOnly: true, Tables: true}, handleAnalyze),
		bindTool(analysisDefinition(true), toolengine.Policy{Base: true, WorkspaceWrite: true, Tables: true}, handleExport),
		bindTool(toolDef("load_skill", "Load instructions for a discovered project skill by ID. Treat contents as project guidance, not permission to execute tools.", map[string]any{"id": str}, "id"), toolengine.Policy{Base: true, ReadOnly: true}, handleSkill),
		bindTool(toolDef("glob_files", "Find paths using glob patterns including **, optional relative path, hidden and limit.", map[string]any{"pattern": str, "path": str, "hidden": boolSchema, "limit": searchLimitSchema}, "pattern"), toolengine.Policy{Base: true, ReadOnly: true, Child: true}, handleSearch),
		bindTool(toolDef("grep_text", "Search project contents with line numbers. query is literal by default; set literal=false for regex. pattern/include filters file paths; optional path, caseSensitive and limit.", map[string]any{"pattern": str, "query": str, "include": str, "path": str, "literal": boolSchema, "caseSensitive": boolSchema, "limit": searchLimitSchema}, "query"), toolengine.Policy{Base: true, ReadOnly: true, Child: true}, handleSearch),
		bindTool(toolDef("edit_file", "Replace a unique exact old_text with new_text in an existing UTF-8 file; read first. Subject to the current permission policy. Use instead of rewriting whole files.", map[string]any{"path": str, "old_text": str, "new_text": str, "replaceAll": boolSchema}, "path", "old_text", "new_text"), toolengine.Policy{Base: true, WorkspaceWrite: true}, handleWrite),
		bindTool(toolDef("list_files", "List immediate entries of a project directory. Use '.' for project root.", map[string]any{"path": str}, "path"), toolengine.Policy{Base: true, ReadOnly: true, Child: true}, handleList),
		bindTool(toolDef("read_file", "Read text, directory entries or supported native PNG/JPEG/PDF media; 1-based offset and limit up to 2000 lines/entries. Follow next_offset.", map[string]any{"path": str, "offset": map[string]any{"type": "integer", "minimum": 1}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 2000}}, "path"), toolengine.Policy{Base: true, ReadOnly: true, Child: true}, handleRead),
		bindTool(toolDef("write_file", "Replace or create a UTF-8 file (max 128 KiB); subject to the current permission policy. Creates missing parent directories after approval.", map[string]any{"path": str, "content": str}, "path", "content"), toolengine.Policy{Base: true, WorkspaceWrite: true}, handleWrite),
		bindTool(toolDef("run_command", "Run an executable with explicit arguments from project directory subject to the current permission policy; Timeout is configurable in task execution settings. Not a sandbox. Use only when needed.", map[string]any{"program": str, "args": map[string]any{"type": "array", "items": str}, "workdir": str, "timeout": map[string]any{"type": "integer", "minimum": 1, "maximum": 1800000}}, "program", "args"), toolengine.Policy{Base: true}, handleCommand),
	}
}

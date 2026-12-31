package provider

// ContinuationTodoSnapshotName identifies a host-owned, local-only task state.
const ContinuationTodoSnapshotName = "__reasonix_continuation_todos__"

func IsContinuationTodoSnapshot(m Message) bool {
	return m.Role == RoleTool && m.LocalOnly && m.Name == ContinuationTodoSnapshotName && m.ToolCallID == LocalOnlyToolID
}

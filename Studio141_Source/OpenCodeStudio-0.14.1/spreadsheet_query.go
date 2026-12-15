package main

import (
	"context"
	"encoding/json"
	"errors"
	"opencode-studio/internal/spreadsheet"
)

func tableQueryDefinition() map[string]any {
	n := map[string]string{"type": "integer"}
	return toolDef("query_spreadsheet", "Calculate across an entire attached worksheet locally, or search its cells. operation: sum, count, min, max, or search. Numeric operations require column (1-based); optional start_row/end_row default to all used rows, optional filter_column/filter_value apply an exact raw-value match to rows. Search uses query (literal, case-insensitive), optional column, returns up to 100 matches with total count. Explicitly exclude headers if needed. Sum uses exact decimal arithmetic; invalid values are reported. Do not use for dates/IDs unless intended. No code execution.", map[string]any{"table_id": str, "sheet": str, "operation": str, "column": n, "start_row": n, "end_row": n, "filter_column": n, "filter_value": str, "query": str}, "table_id", "sheet", "operation")
}

func (c *Core) querySpreadsheet(ctx context.Context, sid, args string) (string, error) {
	var q spreadsheet.QueryRequest
	if e := json.Unmarshal([]byte(args), &q); e != nil {
		return "", e
	}
	c.mu.Lock()
	allowed := tableInSession(c.sessions[sid], q.ID)
	c.mu.Unlock()
	if !allowed || !validTableID(q.ID) {
		return "", errors.New("只允许查询当前聊天已发送的表格")
	}
	book, e := c.loadTable(q.ID)
	if e != nil {
		return "", e
	}
	var s *spreadsheet.Sheet
	for i := range book.Sheets {
		if book.Sheets[i].Name == q.Sheet {
			s = &book.Sheets[i]
			break
		}
	}
	if s == nil {
		return "", errors.New("工作表不存在")
	}
	return spreadsheet.Query(ctx, s, q)
}

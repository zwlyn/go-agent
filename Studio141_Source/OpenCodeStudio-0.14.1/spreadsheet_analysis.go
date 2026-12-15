package main

import (
	"context"
	"encoding/json"
	"errors"
	"opencode-studio/internal/spreadsheet"
)

func analysisDefinition(export bool) map[string]any {
	n := map[string]string{"type": "integer"}
	ints := map[string]any{"type": "array", "items": n}
	src := map[string]any{"type": "object", "properties": map[string]any{"table_id": str, "sheet": str, "start_row": n, "end_row": n, "keys": ints, "values": ints}, "required": []string{"table_id", "sheet"}, "additionalProperties": false}
	fields := map[string]any{"operation": str, "left": src, "right": src, "join": str, "tolerance": str, "offset": n, "limit": n}
	desc := "All-row local analytics: headers (infer multi-row merged labels; left.start_row/end_row override), group (sum values by composite keys), join (inner/left/full, duplicate keys produce all matches), reconcile (one amount column per side, aggregate keys then left-right, nonnegative tolerance). Set start_row to first data row. Raw exact keys, blanks excluded and counted. Offset zero-based; limit <=100. Formula caches may be stale. For full results use export_spreadsheet_analysis."
	if export {
		fields["output_path"] = str
		return toolDef("export_spreadsheet_analysis", "Same parameters and calculations as analyze_spreadsheet. Export ALL rows to new relative .xlsx or .csv; no overwrite, write permission required.", fields, "operation", "left", "output_path")
	}
	return toolDef("analyze_spreadsheet", desc, fields, "operation", "left")
}
func (c *Core) analysisSheet(sid string, src spreadsheet.AnalysisSource) (*spreadsheet.Sheet, error) {
	c.mu.Lock()
	allowed := tableInSession(c.sessions[sid], src.ID)
	c.mu.Unlock()
	if !allowed || !validTableID(src.ID) {
		return nil, errors.New("表格未附加到当前聊天")
	}
	b, e := c.loadTable(src.ID)
	if e != nil {
		return nil, e
	}
	for i := range b.Sheets {
		if b.Sheets[i].Name == src.Sheet {
			return &b.Sheets[i], nil
		}
	}
	return nil, errors.New("工作表不存在")
}

// Adapter resolves only the current session's authorized snapshots. The engine never sees Core.
func (c *Core) calculateAnalysis(ctx context.Context, sid string, q spreadsheet.AnalysisRequest) (spreadsheet.AnalysisResult, error) {
	return spreadsheet.Analyze(ctx, q, func(src spreadsheet.AnalysisSource) (*spreadsheet.Sheet, error) { return c.analysisSheet(sid, src) })
}
func (c *Core) analyzeSpreadsheet(ctx context.Context, sid, args string) (string, error) {
	var q spreadsheet.AnalysisRequest
	if e := json.Unmarshal([]byte(args), &q); e != nil {
		return "", e
	}
	r, e := c.calculateAnalysis(ctx, sid, q)
	if e != nil {
		return "", e
	}
	if q.Offset < 0 || q.Offset > len(r.Rows) || q.Limit < 0 {
		return "", errors.New("分页参数无效")
	}
	if q.Limit == 0 {
		q.Limit = 30
	}
	q.Limit = min(q.Limit, 100)
	total := len(r.Rows)
	end := min(total, q.Offset+q.Limit)
	r.Rows = r.Rows[q.Offset:end]
	for {
		v, e := json.Marshal(map[string]any{"columns": r.Columns, "rows": r.Rows, "total_rows": total, "offset": q.Offset, "next_offset": q.Offset + len(r.Rows), "truncated": q.Offset+len(r.Rows) < total, "stats": r.Stats, "notes": r.Notes})
		if e != nil {
			return "", e
		}
		if len(v) <= maxTableReply {
			return string(v), nil
		}
		if len(r.Rows) <= 1 {
			return "", errors.New("单行结果过长，请缩小值列范围")
		}
		r.Rows = r.Rows[:len(r.Rows)/2]
	}
}

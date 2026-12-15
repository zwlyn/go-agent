package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"opencode-studio/internal/spreadsheet"
	"os"
	"path/filepath"
	"strings"
)

func (c *Core) exportSpreadsheet(ctx context.Context, sid, root, args string) (string, error) {
	var q spreadsheet.AnalysisRequest
	if e := json.Unmarshal([]byte(args), &q); e != nil {
		return "", e
	}
	ext := strings.ToLower(filepath.Ext(q.Output))
	if ext != ".csv" && ext != ".xlsx" {
		return "", errors.New("导出文件必须为 .csv 或 .xlsx")
	}
	p, e := workspacePath(root, q.Output, true)
	if e != nil {
		return "", e
	}
	if _, e = os.Lstat(p); !os.IsNotExist(e) {
		return "", errors.New("目标已存在或无法检查，拒绝覆盖")
	}
	r, e := c.calculateAnalysis(ctx, sid, q)
	if e != nil {
		return "", e
	}
	if !c.approve(ctx, sid, "export_spreadsheet_analysis", []string{p}, fmt.Sprintf("导出 %s：%d 行 × %d 列；不覆盖已有文件。XLSX 以文本单元格保存精确值。", q.Operation, len(r.Rows), len(r.Columns))) {
		return "用户拒绝或任务取消", nil
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	if e = ctx.Err(); e != nil {
		return "", e
	}
	checked, e := workspacePath(root, q.Output, true)
	if e != nil || checked != p {
		return "", errors.New("审批后路径变化")
	}
	f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return "", e
	}
	success := false
	defer func() {
		f.Close()
		if !success {
			os.Remove(p)
		}
	}()
	escaped := 0
	if ext == ".csv" {
		escaped, e = spreadsheet.WriteCSV(ctx, f, r)
	} else {
		e = spreadsheet.WriteXLSX(ctx, f, r)
	}
	if e == nil {
		e = f.Close()
	}
	if e != nil {
		return "", e
	}
	success = true
	b, _ := json.Marshal(map[string]any{"export_path": q.Output, "rows": len(r.Rows), "columns": len(r.Columns), "stats": r.Stats, "csv_formula_cells_escaped": escaped, "note": "All result rows exported. XLSX cells are text to preserve exact decimal and identifiers; CSV readers may infer types. Open from workspace file tree or use Download."})
	return string(b), nil
}

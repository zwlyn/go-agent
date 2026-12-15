package spreadsheet

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Inference is deliberately advisory: never changes the worksheet, and never silently
// excludes data from a subsequent analytic query. Explicit start/end overrides it.
func InferHeaders(ctx context.Context, s *Sheet, q AnalysisSource) (AnalysisResult, error) {
	r := AnalysisResult{Columns: []string{"column", "header", "source_cells"}, Rows: [][]string{}, Stats: map[string]int{}, Notes: []string{"Header inference is heuristic, not a data mutation. Confirm data start row and exact key/value column numbers before analytics. Only explicit merged header rectangles inherit their anchor value; empty data cells are never forward-filled."}}
	if s.Rows == 0 || s.Cols == 0 {
		return r, errors.New("工作表为空")
	}
	maxScan := min(30, s.Rows)
	if q.End > 0 {
		maxScan = q.End
	}
	if maxScan > 200 || maxScan > s.Rows || q.Start < 0 || q.End < 0 {
		return r, errors.New("表头必须位于前200行")
	}
	cells := map[[2]int]Cell{}
	counts := map[int]int{}
	textCounts := map[int]int{}
	numCounts := map[int]int{}
	for i, c := range s.Cells {
		if i%1024 == 0 && ctx.Err() != nil {
			return r, ctx.Err()
		}
		if c.Row > maxScan || c.Value == "" {
			continue
		}
		cells[[2]int{c.Row, c.Col}] = c
		counts[c.Row]++
		if _, ok := ParseDecimal(c.Value); ok {
			numCounts[c.Row]++
		} else {
			textCounts[c.Row]++
		}
	}
	end := q.End
	start := q.Start
	if end == 0 {
		scoreBest := -1
		second := -1
		best := 0
		for i := 1; i <= maxScan; i++ {
			n := counts[i]
			if n < min(2, s.Cols) || textCounts[i] == 0 {
				continue
			}
			score := textCounts[i]*5 + min(n, s.Cols)*2 - numCounts[i]*3
			for j := i + 1; j <= min(i+3, maxScan); j++ {
				if counts[j] > 0 {
					score += numCounts[j] * 3
					if counts[j] >= n {
						score += 3
					}
					break
				}
			}
			if score > scoreBest {
				second = scoreBest
				scoreBest = score
				best = i
			} else if score > second {
				second = score
			}
		}
		if best == 0 {
			return r, errors.New("无法可靠识别表头，请明确指定 start_row/end_row")
		}
		end = best
		start = best
		r.Stats["heuristic_score"] = scoreBest
		r.Stats["candidate_margin"] = max(0, scoreBest-second)
		r.Notes = append(r.Notes, "Automatically suggested header, not confirmed. Repeated all-text data rows may be indistinguishable from headers.")
		for _, m := range s.Merges {
			p := strings.Split(m, ":")
			if len(p) != 2 {
				continue
			}
			r1, c1, e1 := ParseCoordinate(p[0])
			r2, c2, e2 := ParseCoordinate(p[1])
			if e1 != nil || e2 != nil || r1 >= end || r1 < max(1, end-3) || r2 > end || c2-c1+1 >= s.Cols {
				continue
			}
			if c2 > c1 && counts[r1] > 0 {
				start = min(start, r1)
			}
		}
	} else {
		if start == 0 {
			start = end
		}
		if start > end || end-start >= 12 {
			return r, errors.New("表头范围无效，每次最多12行")
		}
		r.Notes = append(r.Notes, "Explicit header range supplied by caller.")
	}
	r.Stats["header_start_row"] = start
	r.Stats["header_end_row"] = end
	r.Stats["suggested_data_start_row"] = end + 1
	// Expand only actual merged regions whose anchor is within the selected header.
	inherited := map[[2]int]Cell{}
	expanded := 0
	for _, m := range s.Merges {
		p := strings.Split(m, ":")
		if len(p) != 2 {
			continue
		}
		r1, c1, e1 := ParseCoordinate(p[0])
		r2, c2, e2 := ParseCoordinate(p[1])
		if e1 != nil || e2 != nil || r1 < start || r1 > end || r2 < r1 || c2 < c1 {
			continue
		}
		anchor, ok := cells[[2]int{r1, c1}]
		if !ok {
			continue
		}
		for row := r1; row <= min(end, r2); row++ {
			for col := c1; col <= min(c2, s.Cols); col++ {
				expanded++
				if expanded > 500000 {
					return r, errors.New("表头合并范围过大")
				}
				if expanded%1024 == 0 && ctx.Err() != nil {
					return r, ctx.Err()
				}
				inherited[[2]int{row, col}] = anchor
			}
		}
	}
	seen := map[string]int{}
	for col := 1; col <= s.Cols; col++ {
		names, coords := []string{}, []string{}
		for row := start; row <= end; row++ {
			v, ok := cells[[2]int{row, col}]
			if !ok {
				v, ok = inherited[[2]int{row, col}]
			}
			if !ok || strings.TrimSpace(v.Value) == "" {
				continue
			}
			if len(names) == 0 || names[len(names)-1] != v.Value {
				names = append(names, v.Value)
				coords = append(coords, ColumnName(v.Col)+fmt.Sprint(v.Row))
			}
		}
		name := strings.Join(names, " / ")
		if name == "" {
			name = "[blank]"
		}
		seen[name]++
		r.Rows = append(r.Rows, []string{ColumnName(col), name, strings.Join(coords, ", ")})
	}
	for _, n := range seen {
		if n > 1 {
			r.Stats["duplicate_header_labels"] += n
		}
	}
	return r, nil
}

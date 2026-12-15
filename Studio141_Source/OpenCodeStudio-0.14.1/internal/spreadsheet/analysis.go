package spreadsheet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

type AnalysisSource struct {
	ID     string `json:"table_id"`
	Sheet  string `json:"sheet"`
	Start  int    `json:"start_row"`
	End    int    `json:"end_row"`
	Keys   []int  `json:"keys"`
	Values []int  `json:"values"`
}
type AnalysisRequest struct {
	Operation string         `json:"operation"`
	Left      AnalysisSource `json:"left"`
	Right     AnalysisSource `json:"right"`
	Join      string         `json:"join"`
	Tolerance string         `json:"tolerance"`
	Offset    int            `json:"offset"`
	Limit     int            `json:"limit"`
	Output    string         `json:"output_path"`
}
type AnalysisResult struct {
	Columns []string       `json:"columns"`
	Rows    [][]string     `json:"rows"`
	Stats   map[string]int `json:"stats"`
	Notes   []string       `json:"notes"`
}

type arow struct {
	n            int
	key          string
	keys, values []string
	numeric      []*big.Rat
}

func selectedRows(ctx context.Context, s *Sheet, q AnalysisSource, numeric bool) ([]arow, int, int, error) {
	if q.Start < 1 || len(q.Keys) < 1 || len(q.Keys) > 12 || len(q.Values) > 40 || numeric && len(q.Values) < 1 {
		return nil, 0, 0, errors.New("请指定数据起始行、键列及所需值列")
	}
	if q.End == 0 {
		q.End = s.Rows
	}
	if q.End < q.Start || q.End > s.Rows || q.End-q.Start > 500000 {
		return nil, 0, 0, errors.New("数据行范围无效")
	}
	cols := map[int]bool{}
	for _, col := range append(append([]int{}, q.Keys...), q.Values...) {
		if col < 1 || col > s.Cols {
			return nil, 0, 0, errors.New("列号无效")
		}
		cols[col] = true
	}
	rows := map[int]map[int]Cell{}
	for i, x := range s.Cells {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, 0, 0, ctx.Err()
		}
		if x.Row < q.Start || x.Row > q.End || !cols[x.Col] {
			continue
		}
		if rows[x.Row] == nil {
			rows[x.Row] = map[int]Cell{}
		}
		rows[x.Row][x.Col] = x
	}
	out := []arow{}
	blank, invalid := 0, 0
	for n := q.Start; n <= q.End; n++ {
		if n%1024 == 0 && ctx.Err() != nil {
			return nil, 0, 0, ctx.Err()
		}
		r := arow{n: n}
		cells := rows[n]
		bad := false
		for _, col := range q.Keys {
			v := cells[col].Value
			r.keys = append(r.keys, v)
			if strings.TrimSpace(v) == "" {
				bad = true
			}
		}
		if bad {
			blank++
			continue
		}
		k, _ := json.Marshal(r.keys)
		r.key = string(k)
		for _, col := range q.Values {
			x := cells[col]
			r.values = append(r.values, x.Value)
			if numeric {
				v, ok := ParseDecimal(x.Value)
				if !ok || (x.Kind != "number" && x.Kind != "text") {
					invalid++
					v = nil
				}
				r.numeric = append(r.numeric, v)
			}
		}
		out = append(out, r)
	}
	return out, blank, invalid, nil
}

type agroup struct {
	keys           []string
	sums           []*big.Rat
	count, invalid int
}

func groupRows(rows []arow, n int) map[string]*agroup {
	out := map[string]*agroup{}
	for _, r := range rows {
		g := out[r.key]
		if g == nil {
			g = &agroup{keys: r.keys, sums: make([]*big.Rat, n)}
			for i := range g.sums {
				g.sums[i] = new(big.Rat)
			}
			out[r.key] = g
		}
		g.count++
		for i, v := range r.numeric {
			if v == nil {
				g.invalid++
				continue
			}
			g.sums[i].Add(g.sums[i], v)
		}
	}
	return out
}
func sortedKeys(a, b map[string]*agroup) []string {
	m := map[string]bool{}
	for k := range a {
		m[k] = true
	}
	for k := range b {
		m[k] = true
	}
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func Analyze(ctx context.Context, q AnalysisRequest, load func(AnalysisSource) (*Sheet, error)) (AnalysisResult, error) {
	result := AnalysisResult{Rows: [][]string{}, Stats: map[string]int{}, Notes: []string{"Exact raw key matching; blank keys excluded; invalid numeric cells counted; sums include valid values only (partial if invalid). Formula caches may be stale."}}
	l, e := load(q.Left)
	if e != nil {
		return result, e
	}
	if q.Operation == "headers" {
		return InferHeaders(ctx, l, q.Left)
	}
	if q.Operation != "group" && q.Operation != "join" && q.Operation != "reconcile" {
		return result, errors.New("未知表格分析操作")
	}
	left, bl, il, e := selectedRows(ctx, l, q.Left, q.Operation != "join")
	if e != nil {
		return result, e
	}
	result.Stats["left_rows"] = len(left)
	result.Stats["left_blank_keys"] = bl
	result.Stats["left_invalid_values"] = il
	result.Stats["left_duplicate_key_rows"] = duplicateKeyRows(left)
	for _, v := range q.Left.Keys {
		result.Columns = append(result.Columns, "key_"+ColumnName(v))
	}
	if q.Operation == "group" {
		g := groupRows(left, len(q.Left.Values))
		result.Columns = append(result.Columns, "row_count", "invalid_values")
		for _, v := range q.Left.Values {
			result.Columns = append(result.Columns, "sum_"+ColumnName(v))
		}
		for _, k := range sortedKeys(g, nil) {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			x := g[k]
			r := append(append([]string{}, x.keys...), fmt.Sprint(x.count), fmt.Sprint(x.invalid))
			for _, v := range x.sums {
				r = append(r, DecimalString(v))
			}
			if len(result.Rows) >= 100000 || (len(result.Rows)+1)*len(result.Columns) > 500000 {
				return result, errors.New("分组结果超过10万行或50万单元格，请缩小范围")
			}
			result.Rows = append(result.Rows, r)
		}
		return result, nil
	}
	rightSheet, e := load(q.Right)
	if e != nil {
		return result, e
	}
	if len(q.Left.Keys) != len(q.Right.Keys) {
		return result, errors.New("左右关联键数量必须相同")
	}
	right, br, ir, e := selectedRows(ctx, rightSheet, q.Right, q.Operation == "reconcile")
	if e != nil {
		return result, e
	}
	result.Stats["right_rows"] = len(right)
	result.Stats["right_blank_keys"] = br
	result.Stats["right_invalid_values"] = ir
	result.Stats["right_duplicate_key_rows"] = duplicateKeyRows(right)
	if q.Operation == "reconcile" {
		if len(q.Left.Values) != 1 || len(q.Right.Values) != 1 {
			return result, errors.New("核对需各指定一列金额")
		}
		tol := new(big.Rat)
		if q.Tolerance != "" {
			var ok bool
			tol, ok = ParseDecimal(q.Tolerance)
			if !ok || tol.Sign() < 0 {
				return result, errors.New("容差必须非负十进制数")
			}
		}
		a, b := groupRows(left, 1), groupRows(right, 1)
		result.Columns = append(result.Columns, "left_count", "right_count", "left_sum", "right_sum", "difference_left_minus_right", "status", "invalid_values")
		for _, k := range sortedKeys(a, b) {
			x, y := a[k], b[k]
			lv, rv := new(big.Rat), new(big.Rat)
			lc, rc, invalid := 0, 0, 0
			var keys []string
			if x != nil {
				keys = x.keys
				lc = x.count
				invalid += x.invalid
				lv = x.sums[0]
			}
			if y != nil {
				keys = y.keys
				rc = y.count
				invalid += y.invalid
				rv = y.sums[0]
			}
			d := new(big.Rat).Sub(lv, rv)
			status := "equal"
			switch {
			case invalid > 0:
				status = "invalid_values"
			case x == nil:
				status = "right_only"
			case y == nil:
				status = "left_only"
			case d.Sign() == 0:
			case new(big.Rat).Abs(d).Cmp(tol) <= 0:
				status = "within_tolerance"
			default:
				status = "different"
			}
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			if len(result.Rows) >= 100000 || (len(result.Rows)+1)*len(result.Columns) > 500000 {
				return result, errors.New("核对结果超过10万行或50万单元格，请缩小范围")
			}
			result.Stats[status]++
			result.Rows = append(result.Rows, append(append([]string{}, keys...), fmt.Sprint(lc), fmt.Sprint(rc), DecimalString(lv), DecimalString(rv), DecimalString(d), status, fmt.Sprint(invalid)))
		}
		return result, nil
	}
	if q.Join == "" {
		q.Join = "left"
	}
	if q.Join != "left" && q.Join != "inner" && q.Join != "full" {
		return result, errors.New("join 仅支持 inner、left、full")
	}
	result.Columns = append(result.Columns, "left_row", "right_row")
	for _, v := range q.Left.Values {
		result.Columns = append(result.Columns, "left_"+ColumnName(v))
	}
	for _, v := range q.Right.Values {
		result.Columns = append(result.Columns, "right_"+ColumnName(v))
	}
	idx := map[string][]arow{}
	for _, r := range right {
		idx[r.key] = append(idx[r.key], r)
	}
	matched := map[string]bool{}
	outputBytes := 0
	add := func(a, b *arow) error {
		if len(result.Rows) >= 100000 || (len(result.Rows)+1)*len(result.Columns) > 500000 {
			return errors.New("关联结果超过10万行或50万单元格；请缩小范围，未返回部分结果")
		}
		var keys []string
		ar, br := "", ""
		av, bv := make([]string, len(q.Left.Values)), make([]string, len(q.Right.Values))
		if a != nil {
			keys = a.keys
			ar = fmt.Sprint(a.n)
			av = a.values
		}
		if b != nil {
			keys = b.keys
			br = fmt.Sprint(b.n)
			bv = b.values
		}
		r := append(append([]string{}, keys...), ar, br)
		r = append(r, av...)
		r = append(r, bv...)
		for _, v := range r {
			outputBytes += len(v)
			if outputBytes > 32<<20 {
				return errors.New("关联结果文本超过32 MiB，请缩小范围")
			}
		}
		result.Rows = append(result.Rows, r)
		return nil
	}
	for i := range left {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		a := &left[i]
		bs := idx[a.key]
		if len(bs) == 0 {
			result.Stats["left_unmatched"]++
			if q.Join != "inner" {
				if e = add(a, nil); e != nil {
					return result, e
				}
			}
			continue
		}
		matched[a.key] = true
		for j := range bs {
			if e = add(a, &bs[j]); e != nil {
				return result, e
			}
		}
	}
	for i := range right {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		b := &right[i]
		if !matched[b.key] {
			result.Stats["right_unmatched"]++
			if q.Join == "full" {
				if e = add(nil, b); e != nil {
					return result, e
				}
			}
		}
	}
	return result, nil
}
func duplicateKeyRows(rows []arow) int {
	seen := map[string]bool{}
	n := 0
	for _, r := range rows {
		if seen[r.key] {
			n++
		}
		seen[r.key] = true
	}
	return n
}

package spreadsheet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

type QueryRequest struct {
	ID          string  `json:"table_id"`
	Sheet       string  `json:"sheet"`
	Op          string  `json:"operation"`
	Col         int     `json:"column"`
	Start       int     `json:"start_row"`
	End         int     `json:"end_row"`
	FilterCol   int     `json:"filter_column"`
	FilterValue *string `json:"filter_value"`
	Query       string  `json:"query"`
}

func Query(ctx context.Context, s *Sheet, q QueryRequest) (string, error) {
	if q.Start == 0 {
		q.Start = 1
	}
	if q.End == 0 {
		q.End = s.Rows
	}
	if q.Start < 1 || q.End < q.Start || q.End > s.Rows || q.Col < 0 || q.Col > s.Cols || q.FilterCol < 0 || q.FilterCol > s.Cols || (q.FilterCol > 0) != (q.FilterValue != nil) {
		return "", errors.New("无效查询范围、列或筛选参数")
	}
	switch q.Op {
	case "sum", "count", "min", "max":
		if q.Col < 1 {
			return "", errors.New("需要指定列号")
		}
	case "search":
		if q.Query == "" || len(q.Query) > 1000 {
			return "", errors.New("请输入搜索词")
		}
	default:
		return "", errors.New("未知操作")
	}
	filter := map[int]string{}
	if q.FilterCol > 0 {
		for _, x := range s.Cells {
			if x.Col == q.FilterCol {
				filter[x.Row] = x.Value
			}
		}
	}
	match := func(row int) bool {
		return row >= q.Start && row <= q.End && (q.FilterCol == 0 || filter[row] == *q.FilterValue)
	}
	numeric, nonNumeric, nonEmpty, formulas, totalMatches := 0, 0, 0, 0, 0
	var value *big.Rat
	var found []Cell
	size := 0
	for i, x := range s.Cells {
		if i%1024 == 0 && ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !match(x.Row) || (q.Col != 0 && q.Col != x.Col) {
			continue
		}
		if q.Op == "search" {
			if strings.Contains(strings.ToLower(x.Value), strings.ToLower(q.Query)) || strings.Contains(strings.ToLower(x.Formula), strings.ToLower(q.Query)) {
				totalMatches++
				if len(found) < 100 && size+len(x.Value)+len(x.Formula) < 12000 {
					found = append(found, x)
					size += len(x.Value) + len(x.Formula)
				}
			}
			continue
		}
		if x.Formula != "" {
			formulas++
		}
		if x.Value == "" {
			continue
		}
		nonEmpty++
		if x.Kind != "number" && x.Kind != "text" {
			nonNumeric++
			continue
		}
		n, ok := ParseDecimal(x.Value)
		if !ok {
			nonNumeric++
			continue
		}
		numeric++
		if value == nil {
			value = new(big.Rat).Set(n)
		} else {
			switch q.Op {
			case "sum":
				value.Add(value, n)
			case "min":
				if n.Cmp(value) < 0 {
					value.Set(n)
				}
			case "max":
				if n.Cmp(value) > 0 {
					value.Set(n)
				}
			}
		}
	}
	result := map[string]any{"sheet": s.Name, "operation": q.Op, "start_row": q.Start, "end_row": q.End, "column": q.Col, "filter_column": q.FilterCol, "filter_value": q.FilterValue, "scope": "all matching stored cells in requested range"}
	if q.Op == "search" {
		result["total_matches"] = totalMatches
		result["matches"] = found
		result["truncated"] = len(found) < totalMatches
	} else {
		result["numeric_count"] = numeric
		result["non_numeric_count"] = nonNumeric
		result["nonempty_count"] = nonEmpty
		result["formula_cells"] = formulas
		result["note"] = "Empty cells omitted; formula caches may be stale; numeric strings parsed only because user/model requested numeric operation; raw date/percent values not formatted."
		if q.Op == "count" {
			result["result"] = nonEmpty
		} else if value != nil {
			result["result"] = DecimalString(value)
		} else {
			result["result"] = nil
		}
	}
	b, e := json.Marshal(result)
	if e != nil {
		return "", e
	}
	if len(b) > 24000 {
		return "", fmt.Errorf("查询结果过长，请缩小范围")
	}
	return string(b), nil
}

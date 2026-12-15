package spreadsheet

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestIndependentAnalysisAndExport(t *testing.T) {
	left, e := Parse("left.csv", []byte("id,amount\n001,0.1\n001,0.2\n002,1\n"))
	if e != nil {
		t.Fatal(e)
	}
	right, e := Parse("right.csv", []byte("id,amount\n001,0.3\n003,2\n"))
	if e != nil {
		t.Fatal(e)
	}
	req := AnalysisRequest{Operation: "reconcile", Left: AnalysisSource{ID: "L", Start: 2, Keys: []int{1}, Values: []int{2}}, Right: AnalysisSource{ID: "R", Start: 2, Keys: []int{1}, Values: []int{2}}}
	ctx := context.Background()
	loader := func(s AnalysisSource) (*Sheet, error) {
		switch s.ID {
		case "L":
			return &left.Sheets[0], nil
		case "R":
			return &right.Sheets[0], nil
		}
		return nil, errors.New("not authorized")
	}
	out, e := Analyze(ctx, req, loader)
	if e != nil || out.Stats["equal"] != 1 || out.Stats["left_only"] != 1 || out.Stats["right_only"] != 1 {
		t.Fatal(out, e)
	}
	var b bytes.Buffer
	if e = WriteXLSX(ctx, &b, out); e != nil {
		t.Fatal(e)
	}
	book, e := Parse("result.xlsx", b.Bytes())
	if e != nil || book.Sheets[0].Rows != 4 {
		t.Fatal(book, e)
	}
	req.Right.ID = "unknown"
	if _, e = Analyze(ctx, req, loader); e == nil {
		t.Fatal("loader error swallowed")
	}
}

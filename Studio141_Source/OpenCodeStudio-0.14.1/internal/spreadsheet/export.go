package spreadsheet

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Export values as inert inline strings. IDs retain leading zeroes and formulas never run.
// CSV has no cell typing; neutralize formula-like values (reported in the result).
func csvSafe(v string) (string, bool) {
	s := strings.TrimLeft(v, " \t\r\n")
	if s != "" && strings.ContainsRune("=+-@", rune(s[0])) {
		if _, ok := ParseDecimal(s); !ok {
			return "'" + v, true
		}
	}
	if strings.HasPrefix(v, "\t") || strings.HasPrefix(v, "\r") || strings.HasPrefix(v, "\n") {
		return "'" + v, true
	}
	return v, false
}
func WriteCSV(ctx context.Context, w io.Writer, r AnalysisResult) (int, error) {
	if _, e := io.WriteString(w, "\xef\xbb\xbf"); e != nil {
		return 0, e
	}
	cw := csv.NewWriter(w)
	count := 0
	write := func(row []string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		a := make([]string, len(row))
		for i, v := range row {
			var changed bool
			a[i], changed = csvSafe(v)
			if changed {
				count++
			}
		}
		return cw.Write(a)
	}
	if e := write(r.Columns); e != nil {
		return count, e
	}
	for _, row := range r.Rows {
		if e := write(row); e != nil {
			return count, e
		}
	}
	cw.Flush()
	return count, cw.Error()
}
func WriteXLSX(ctx context.Context, w io.Writer, r AnalysisResult) error {
	z := zip.NewWriter(w)
	parts := [][2]string{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Result" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
	}
	for _, p := range parts {
		f, e := z.Create(p[0])
		if e != nil {
			return e
		}
		if _, e = io.WriteString(f, p[1]); e != nil {
			return e
		}
	}
	f, e := z.Create("xl/worksheets/sheet1.xml")
	if e != nil {
		return e
	}
	if _, e = io.WriteString(f, `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`); e != nil {
		return e
	}
	write := func(n int, row []string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if _, e := fmt.Fprintf(f, `<row r="%d">`, n); e != nil {
			return e
		}
		for j, v := range row {
			if utf8.RuneCountInString(v) > 32767 {
				return errors.New("单元格超过 Excel 文本长度限制")
			}
			for _, ch := range v {
				if ch < 32 && ch != '\t' && ch != '\n' && ch != '\r' || ch == 0xfffe || ch == 0xffff {
					return errors.New("单元格含 XML 不允许的字符")
				}
			}
			if _, e := fmt.Fprintf(f, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">`, ColumnName(j+1), n); e != nil {
				return e
			}
			if e := xml.EscapeText(f, []byte(v)); e != nil {
				return e
			}
			if _, e := io.WriteString(f, `</t></is></c>`); e != nil {
				return e
			}
		}
		_, e := io.WriteString(f, `</row>`)
		return e
	}
	if e = write(1, r.Columns); e != nil {
		return e
	}
	for i, row := range r.Rows {
		if e = write(i+2, row); e != nil {
			return e
		}
	}
	if _, e = io.WriteString(f, `</sheetData></worksheet>`); e != nil {
		return e
	}
	return z.Close()
}

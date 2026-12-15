// Package spreadsheet is independent of sessions and UI.
package spreadsheet

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const MaxFileBytes = 16 << 20
const maxTableCells = 500000
const maxTableXML = 64 << 20

type Cell struct {
	Row     int    `json:"row"`
	Col     int    `json:"col"`
	Value   string `json:"value"`
	Kind    string `json:"kind,omitempty"`
	Formula string `json:"formula,omitempty"`
	Style   string `json:"style,omitempty"`
	Display string `json:"display,omitempty"`
}
type Sheet struct {
	Name   string   `json:"name"`
	Rows   int      `json:"rows"`
	Cols   int      `json:"columns"`
	Hidden bool     `json:"hidden,omitempty"`
	Merges []string `json:"merged_ranges,omitempty"`
	Cells  []Cell   `json:"cells"`
}
type Book struct {
	Name      string   `json:"name"`
	Owner     string   `json:"owner"`
	Format    string   `json:"format"`
	Date1904  bool     `json:"date1904,omitempty"`
	Notes     []string `json:"notes"`
	Sheets    []Sheet  `json:"sheets"`
	count     int
	textBytes int
}

func (b *Book) add(s *Sheet, c Cell) error {
	if c.Row < 1 || c.Row > 1048576 || c.Col < 1 || c.Col > 16384 || len(c.Value) > 1<<20 || len(c.Formula) > 1<<20 {
		return errors.New("表格单元格超出支持范围")
	}
	b.count++
	b.textBytes += len(c.Value) + len(c.Formula) + len(c.Style)
	if b.textBytes > 32<<20 {
		return errors.New("展开后的表格文本超过32 MiB，请拆分工作簿")
	}
	if b.count > maxTableCells {
		return errors.New("表格超过 50 万个单元格，请拆分后上传")
	}
	if c.Row > s.Rows {
		s.Rows = c.Row
	}
	if c.Col > s.Cols {
		s.Cols = c.Col
	}
	s.Cells = append(s.Cells, c)
	return nil
}
func Supports(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".csv", ".tsv", ".xlsx", ".xls":
		return true
	}
	return false
}
func Parse(name string, raw []byte) (*Book, error) {
	if !Supports(name) || len(raw) == 0 || len(raw) > MaxFileBytes {
		return nil, errors.New("仅支持 CSV、TSV、XLSX、XLS，文件不超过16 MiB")
	}
	b := &Book{Name: name, Format: strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")}
	var e error
	switch b.Format {
	case "csv", "tsv":
		e = parseCSV(b, raw)
	case "xlsx":
		e = parseXLSX(b, raw)
	case "xls":
		e = parseXLS(b, raw)
	}
	if e != nil {
		return nil, e
	}
	for _, sh := range b.Sheets {
		if len(sh.Name) > 256 {
			return nil, errors.New("工作表名称过长")
		}
	}
	if len(b.Sheets) == 0 {
		return nil, errors.New("没有可读取的工作表")
	}
	return b, nil
}
func decodeTableText(raw []byte) (string, string, error) {
	if bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}) {
		raw = raw[3:]
	}
	if len(raw) >= 2 && ((raw[0] == 255 && raw[1] == 254) || (raw[0] == 254 && raw[1] == 255)) {
		var bo binary.ByteOrder = binary.LittleEndian
		if raw[0] == 254 {
			bo = binary.BigEndian
		}
		raw = raw[2:]
		if len(raw)%2 != 0 {
			return "", "", errors.New("UTF-16 字节数无效")
		}
		u := make([]uint16, len(raw)/2)
		for i := range u {
			u[i] = bo.Uint16(raw[i*2:])
		}
		return string(utf16.Decode(u)), "UTF-16", nil
	}
	if utf8.Valid(raw) {
		if bytes.Contains(raw, []byte{0}) {
			return "", "", errors.New("CSV 不是有效文本")
		}
		return string(raw), "UTF-8", nil
	}
	return decodeGBK(raw)
}
func parseCSV(b *Book, raw []byte) error {
	text, enc, e := decodeTableText(raw)
	if e != nil {
		return e
	}
	if strings.ContainsRune(text, 0) {
		return errors.New("CSV 含无效 NUL")
	}
	delim := ','
	if b.Format == "tsv" {
		delim = '\t'
	} else {
		best := 1
		for _, d := range []rune{',', ';', '\t'} {
			r := csv.NewReader(strings.NewReader(text))
			r.Comma = d
			r.FieldsPerRecord = -1
			if row, e := r.Read(); e == nil && len(row) > best {
				best = len(row)
				delim = d
			}
		}
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = delim
	r.FieldsPerRecord = -1
	s := Sheet{Name: "Sheet1"}
	for i := 1; ; i++ {
		row, e := r.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return fmt.Errorf("CSV 记录 %d: %w", i, e)
		}
		if i > 1048576 || len(row) > 16384 {
			return errors.New("CSV 行列超限")
		}
		s.Rows = i
		if len(row) > s.Cols {
			s.Cols = len(row)
		}
		for j, v := range row {
			if v != "" {
				if e = b.add(&s, Cell{Row: i, Col: j + 1, Value: v, Kind: "text"}); e != nil {
					return e
				}
			}
		}
	}
	b.Notes = []string{"CSV fields are original text, not automatically converted to numbers or dates; leading zeros preserved. Row numbers are CSV record numbers (quoted multiline fields are one record). Encoding: " + enc}
	b.Sheets = append(b.Sheets, s)
	return nil
}
func ParseCoordinate(ref string) (int, int, error) {
	c := 0
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		c = c*26 + int(ref[i]-'A'+1)
		i++
		if c > 16384 {
			return 0, 0, errors.New("invalid column")
		}
	}
	r, e := strconv.Atoi(ref[i:])
	if e != nil || r < 1 || r > 1048576 || c < 1 {
		return 0, 0, errors.New("invalid cell reference")
	}
	return r, c, nil
}
func ColumnName(c int) string {
	v := ""
	for c > 0 {
		c--
		v = string(rune('A'+c%26)) + v
		c /= 26
	}
	return v
}

type richText struct {
	T    string `xml:"t"`
	Runs []struct {
		T string `xml:"t"`
	} `xml:"r"`
}

func (r richText) text() string {
	var v strings.Builder
	v.WriteString(r.T)
	for _, x := range r.Runs {
		v.WriteString(x.T)
	}
	return v.String()
}
func parseXLSX(b *Book, raw []byte) error {
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		return errors.New("无效或加密的 XLSX")
	}
	files := map[string]*zip.File{}
	for _, f := range z.File {
		if _, ok := files[f.Name]; ok {
			return errors.New("XLSX 包含重复文件")
		}
		files[f.Name] = f
	}
	remaining := int64(maxTableXML)
	read := func(n string, v any) error {
		f := files[n]
		if f == nil {
			return fmt.Errorf("XLSX 缺少 %s", n)
		}
		if f.UncompressedSize64 > uint64(remaining) {
			return errors.New("XLSX 解压数据超过64 MiB")
		}
		r, e := f.Open()
		if e != nil {
			return e
		}
		defer r.Close()
		data, e := io.ReadAll(io.LimitReader(r, remaining+1))
		if e != nil {
			return e
		}
		remaining -= int64(len(data))
		if remaining < 0 {
			return errors.New("XLSX 解压数据超过64 MiB")
		}
		return xml.Unmarshal(data, v)
	}
	var wb struct {
		Sheets []struct {
			Name  string `xml:"name,attr"`
			ID    string `xml:"id,attr"`
			State string `xml:"state,attr"`
		} `xml:"sheets>sheet"`
		Pr struct {
			Date1904 string `xml:"date1904,attr"`
		} `xml:"workbookPr"`
	}
	if e = read("xl/workbook.xml", &wb); e != nil {
		return e
	}
	if len(wb.Sheets) > 128 {
		return errors.New("最多128个工作表")
	}
	var rel struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
			Type   string `xml:"Type,attr"`
			Mode   string `xml:"TargetMode,attr"`
		} `xml:"Relationship"`
	}
	if e = read("xl/_rels/workbook.xml.rels", &rel); e != nil {
		return e
	}
	paths := map[string]string{}
	for _, r := range rel.Items {
		if r.Mode != "External" && strings.HasSuffix(r.Type, "/worksheet") {
			p := path.Clean(path.Join("xl", r.Target))
			if strings.HasPrefix(r.Target, "/") {
				p = strings.TrimPrefix(path.Clean(r.Target), "/")
			}
			if strings.HasPrefix(p, "xl/") {
				paths[r.ID] = p
			}
		}
	}
	var ss struct {
		Items []richText `xml:"si"`
	}
	if files["xl/sharedStrings.xml"] != nil {
		if e = read("xl/sharedStrings.xml", &ss); e != nil {
			return e
		}
	}
	texts := make([]string, len(ss.Items))
	for i, x := range ss.Items {
		texts[i] = x.text()
	}
	var styles struct {
		Formats []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		XF []struct {
			ID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if files["xl/styles.xml"] != nil {
		if e = read("xl/styles.xml", &styles); e != nil {
			return e
		}
	}
	formats := map[int]string{14: "m/d/yy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy", 18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yy h:mm", 45: "mm:ss", 46: "[h]:mm:ss", 47: "mmss.0", 9: "0%", 10: "0.00%"}
	for _, f := range styles.Formats {
		formats[f.ID] = f.Code
	}
	b.Date1904 = wb.Pr.Date1904 == "1" || strings.EqualFold(wb.Pr.Date1904, "true")
	b.Notes = []string{"Numeric values are raw Excel values; number format is supplied when known. Date serials use workbook date system (date1904=" + wb.Pr.Date1904 + "). Formulas are not executed; cached values may be missing or stale. Merged cells keep original coordinates; no forward fill. External links and macros are never executed."}
	for _, w := range wb.Sheets {
		if paths[w.ID] == "" {
			return fmt.Errorf("工作表 %s 类型不支持或缺少关系", w.Name)
		}
		var sh struct {
			Rows []struct {
				R     int `xml:"r,attr"`
				Cells []struct {
					Ref string `xml:"r,attr"`
					T   string `xml:"t,attr"`
					S   int    `xml:"s,attr"`
					V   string `xml:"v"`
					F   *struct {
						Text string `xml:",chardata"`
						Type string `xml:"t,attr"`
					} `xml:"f"`
					IS richText `xml:"is"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
			Merges []struct {
				Ref string `xml:"ref,attr"`
			} `xml:"mergeCells>mergeCell"`
		}
		if e = read(paths[w.ID], &sh); e != nil {
			return e
		}
		s := Sheet{Name: w.Name, Hidden: w.State == "hidden" || w.State == "veryHidden"}
		for _, m := range sh.Merges {
			s.Merges = append(s.Merges, m.Ref)
		}
		lastRow := 0
		for _, row := range sh.Rows {
			rn := row.R
			if rn == 0 {
				rn = lastRow + 1
			}
			lastRow = rn
			lastCol := 0
			for _, x := range row.Cells {
				r, c := rn, lastCol+1
				if x.Ref != "" {
					r, c, e = ParseCoordinate(x.Ref)
					if e != nil {
						return e
					}
				}
				lastCol = c
				v := Cell{Row: r, Col: c, Value: x.V, Kind: x.T}
				switch x.T {
				case "s":
					i, e := strconv.Atoi(x.V)
					if e != nil || i < 0 || i >= len(texts) {
						return errors.New("XLSX 共享字符串索引无效")
					}
					v.Value = texts[i]
					v.Kind = "text"
				case "inlineStr":
					v.Value = x.IS.text()
					v.Kind = "text"
				case "str":
					v.Kind = "text"
				case "b":
					v.Kind = "boolean"
				case "e":
					v.Kind = "error"
				case "d":
					v.Kind = "date"
				default:
					v.Kind = "number"
				}
				if x.S >= 0 && x.S < len(styles.XF) {
					v.Style = formats[styles.XF[x.S].ID]
				}
				if x.F != nil {
					v.Formula = x.F.Text
					if v.Formula == "" {
						v.Formula = "[" + x.F.Type + " formula; source not expanded]"
					}
					if x.V == "" {
						v.Kind = "formula_without_cached_value"
					}
				}
				if v.Value != "" || v.Formula != "" {
					if e = b.add(&s, v); e != nil {
						return e
					}
				}
			}
		}
		b.Sheets = append(b.Sheets, s)
	}
	return nil
}

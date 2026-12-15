package spreadsheet

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"testing"
)

func TestCSVInputChineseAndQuotedFields(t *testing.T) {
	b, e := Parse("a.csv", []byte("\xef\xbb\xbf编码,名称,金额\r\n001,\"甲,乙\",0.1\r\n002,\"甲\n乙\",0.2\r\n"))
	if e != nil {
		t.Fatal(e)
	}
	s := b.Sheets[0]
	if s.Rows != 3 || s.Cols != 3 || s.Cells[3].Value != "001" || s.Cells[7].Value != "甲\n乙" {
		t.Fatalf("%+v", s)
	}
	b, e = Parse("gbk.csv", []byte{0xb1, 0xe0, 0xc2, 0xeb, ',', '1', '\n'})
	if e != nil || b.Sheets[0].Cells[0].Value != "编码" {
		t.Fatalf("%+v %v", b, e)
	}
	if _, e = Parse("bad.csv", []byte("a,\"unterminated")); e == nil {
		t.Fatal("accepted broken CSV")
	}
}
func makeXLSX(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for n, v := range map[string]string{"xl/workbook.xml": `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><workbookPr date1904="0"/><sheets><sheet name="销售" r:id="rId1"/><sheet name="隐藏" state="hidden" r:id="rId2"/></sheets></workbook>`, "xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml" Type="x/worksheet"/><Relationship Id="rId2" Target="worksheets/sheet2.xml" Type="x/worksheet"/></Relationships>`, "xl/sharedStrings.xml": `<sst><si><t>001</t></si><si><r><t>甲</t></r><r><t>乙</t></r></si></sst>`, "xl/styles.xml": `<styleSheet><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/></cellXfs></styleSheet>`, "xl/worksheets/sheet1.xml": `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row><row r="3"><c r="A3"><v>0.1</v></c><c r="B3"><f>A3*2</f><v>0.2</v></c><c r="C3" s="1"><v>45000</v></c><c r="D3"><f>A3+B3</f></c></row><row r="50"><c r="A50" t="inlineStr"><is><t>tail-value</t></is></c></row></sheetData><mergeCells><mergeCell ref="A1:B1"/></mergeCells></worksheet>`, "xl/worksheets/sheet2.xml": `<worksheet><sheetData><row><c t="inlineStr"><is><t>private-sheet</t></is></c></row></sheetData></worksheet>`} {
		f, e := z.Create(n)
		if e != nil {
			t.Fatal(e)
		}
		fmt.Fprint(f, v)
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}
func TestXLSXStructureAndFormula(t *testing.T) {
	b, e := Parse("book.xlsx", makeXLSX(t))
	if e != nil {
		t.Fatal(e)
	}
	s := b.Sheets[0]
	if len(b.Sheets) != 2 || !b.Sheets[1].Hidden || s.Rows != 50 || s.Cols != 4 || s.Cells[0].Value != "001" || s.Cells[1].Col != 3 || s.Cells[1].Value != "甲乙" || s.Cells[3].Formula != "A3*2" || s.Cells[4].Style != "m/d/yy" || s.Cells[5].Kind != "formula_without_cached_value" || s.Merges[0] != "A1:B1" {
		t.Fatalf("%+v", b)
	}
}
func rec(t uint16, p []byte) []byte {
	b := make([]byte, 4+len(p))
	le.PutUint16(b, t)
	le.PutUint16(b[2:], uint16(len(p)))
	copy(b[4:], p)
	return b
}
func makeXLS() []byte {
	bof := func(kind uint16) []byte {
		p := make([]byte, 16)
		le.PutUint16(p, 0x600)
		le.PutUint16(p[2:], kind)
		return rec(0x809, p)
	}
	bound := make([]byte, 12)
	bound[6] = 4
	copy(bound[8:], "Data")
	sst := []byte{1, 0, 0, 0, 1, 0, 0, 0, 2, 0, 1, 0x2d, 0x4e, 0x87, 0x65}
	g := append(bof(5), rec(0x85, bound)...)
	g = append(g, rec(0xfc, sst)...)
	g = append(g, rec(0xa, nil)...)
	le.PutUint32(g[24:], uint32(len(g)))
	sh := bof(0x10)
	p := make([]byte, 10)
	sh = append(sh, rec(0xfd, p)...)
	n := make([]byte, 14)
	le.PutUint16(n, 1)
	le.PutUint16(n[2:], 1)
	le.PutUint64(n[6:], math.Float64bits(12.5))
	sh = append(sh, rec(0x203, n)...)
	sh = append(sh, rec(0xa, nil)...)
	stream := append(g, sh...)
	raw := make([]byte, 512*11)
	copy(raw, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1})
	le.PutUint16(raw[26:], 3)
	le.PutUint16(raw[28:], 0xfffe)
	le.PutUint16(raw[30:], 9)
	le.PutUint16(raw[32:], 6)
	le.PutUint32(raw[44:], 1)
	le.PutUint32(raw[48:], 1)
	le.PutUint32(raw[56:], 4096)
	le.PutUint32(raw[60:], cfbEnd)
	le.PutUint32(raw[68:], cfbEnd)
	for i := 0; i < 109; i++ {
		le.PutUint32(raw[76+i*4:], cfbFree)
	}
	le.PutUint32(raw[76:], 0)
	fat := raw[512:1024]
	for i := 0; i < 128; i++ {
		le.PutUint32(fat[i*4:], cfbFree)
	}
	le.PutUint32(fat, 0xfffffffd)
	le.PutUint32(fat[4:], cfbEnd)
	for i := 2; i < 9; i++ {
		le.PutUint32(fat[i*4:], uint32(i+1))
	}
	le.PutUint32(fat[9*4:], cfbEnd)
	dir := raw[1024:1536]
	for i, c := range "Workbook" {
		le.PutUint16(dir[i*2:], uint16(c))
	}
	le.PutUint16(dir[64:], 18)
	dir[66] = 2
	le.PutUint32(dir[116:], 2)
	le.PutUint64(dir[120:], 4096)
	copy(raw[1536:], stream)
	return raw
}
func TestLegacyXLSBIFF8(t *testing.T) {
	b, e := Parse("old.xls", makeXLS())
	if e != nil {
		t.Fatal(e)
	}
	s := b.Sheets[0]
	if s.Name != "Data" || s.Cells[0].Value != "中文" || s.Cells[1].Value != "12.5" || s.Cells[1].Row != 2 || s.Cells[1].Col != 2 {
		t.Fatalf("%+v", s)
	}
	raw := makeXLS()
	binary.LittleEndian.PutUint32(raw[512+8:], 2)
	if _, e = Parse("broken.xls", raw); e == nil {
		t.Fatal("cycle accepted")
	}
}
func TestXLSSharedStringContinuation(t *testing.T) {
	p := [][]byte{{1, 0, 0, 0, 1, 0, 0, 0, 3, 0, 0, 'A'}, {1, 0x2d, 0x4e, 0x87, 0x65}}
	s, e := readSST(p)
	if e != nil || len(s) != 1 || s[0] != "A中文" {
		t.Fatal(s, e)
	}
}
func TestXLSMiniStream(t *testing.T) {
	large := makeXLS()
	w := large[1536:] // Store the workbook in a 512-byte root mini-stream; the workbook's own length is 256 bytes.
	raw := make([]byte, 512*5)
	copy(raw, large[:512])
	le.PutUint32(raw[60:], 3)
	le.PutUint32(raw[64:], 1)
	fat := raw[512:1024]
	for i := 0; i < 128; i++ {
		le.PutUint32(fat[i*4:], cfbFree)
	}
	le.PutUint32(fat, 0xfffffffd)
	for i := 1; i <= 3; i++ {
		le.PutUint32(fat[i*4:], cfbEnd)
	}
	d := raw[1024:1536]
	for i, ch := range "Root Entry" {
		le.PutUint16(d[i*2:], uint16(ch))
	}
	le.PutUint16(d[64:], 22)
	d[66] = 5
	le.PutUint32(d[116:], 2)
	le.PutUint64(d[120:], 512)
	copy(d[128:256], large[1024:1152])
	le.PutUint32(d[128+116:], 0)
	le.PutUint64(d[128+120:], 256)
	copy(raw[1536:2048], w[:512])
	m := raw[2048:2560]
	for i := 0; i < 128; i++ {
		le.PutUint32(m[i*4:], cfbFree)
	}
	for i := 0; i < 3; i++ {
		le.PutUint32(m[i*4:], uint32(i+1))
	}
	le.PutUint32(m[12:], cfbEnd)
	b, e := Parse("mini.xls", raw)
	if e != nil || len(b.Sheets[0].Cells) != 2 {
		t.Fatal(e, b)
	}
}

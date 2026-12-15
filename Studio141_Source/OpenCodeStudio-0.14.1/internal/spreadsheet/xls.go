package spreadsheet

// Bounded OLE/CFB + BIFF8 reader for ordinary Excel 97–2003 workbooks.
// Does not execute macros, evaluate formula tokens, or follow external links.
import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

var le = binary.LittleEndian

const cfbEnd = uint32(0xfffffffe)
const cfbFree = uint32(0xffffffff)

func cfbWorkbook(raw []byte) ([]byte, error) {
	bad := func() ([]byte, error) { return nil, errors.New("XLS OLE 容器损坏、加密或不支持") }
	if len(raw) < 512 || !bytes.Equal(raw[:8], []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) {
		return bad()
	}
	shift := le.Uint16(raw[30:])
	if (shift != 9 && shift != 12) || le.Uint16(raw[32:]) != 6 || le.Uint16(raw[28:]) != 0xfffe {
		return bad()
	}
	ss := 1 << shift
	if len(raw) < ss || len(raw)%ss != 0 {
		return bad()
	}
	ns := len(raw)/ss - 1
	sector := func(i uint32) []byte {
		if uint64(i) >= uint64(ns) {
			return nil
		}
		start := (int(i) + 1) * ss
		return raw[start : start+ss]
	}
	nfat := le.Uint32(raw[44:])
	if nfat == 0 || nfat > uint32(ns) {
		return bad()
	}
	ids := []uint32{}
	for i := 0; i < 109; i++ {
		x := le.Uint32(raw[76+i*4:])
		if x != cfbFree {
			ids = append(ids, x)
		}
	}
	d := le.Uint32(raw[68:])
	nd := le.Uint32(raw[72:])
	if nd > uint32(ns) {
		return bad()
	}
	visited := map[uint32]bool{}
	for i := uint32(0); i < nd; i++ {
		p := sector(d)
		if p == nil || visited[d] {
			return bad()
		}
		visited[d] = true
		for j := 0; j < ss-4; j += 4 {
			x := le.Uint32(p[j:])
			if x != cfbFree {
				ids = append(ids, x)
			}
		}
		d = le.Uint32(p[ss-4:])
	}
	if uint32(len(ids)) != nfat {
		return bad()
	}
	fat := []uint32{}
	visited = map[uint32]bool{}
	for _, x := range ids {
		p := sector(x)
		if p == nil || visited[x] {
			return bad()
		}
		visited[x] = true
		for j := 0; j < ss; j += 4 {
			fat = append(fat, le.Uint32(p[j:]))
		}
	}
	chain := func(start uint32, table []uint32, get func(uint32) []byte, maxBytes int) ([]byte, error) {
		var out []byte
		seen := map[uint32]bool{}
		for start != cfbEnd {
			if uint64(start) >= uint64(len(table)) || seen[start] {
				return nil, errors.New("XLS 扇区链损坏")
			}
			seen[start] = true
			p := get(start)
			if p == nil || len(out)+len(p) > maxBytes {
				return nil, errors.New("XLS 扇区链超限")
			}
			out = append(out, p...)
			start = table[start]
		}
		return out, nil
	}
	dir, e := chain(le.Uint32(raw[48:]), fat, sector, len(raw))
	if e != nil {
		return nil, e
	}
	type entry struct {
		start uint32
		size  uint64
	}
	var root, wb entry
	found := false
	for i := 0; i+128 <= len(dir); i += 128 {
		p := dir[i : i+128]
		n := int(le.Uint16(p[64:]))
		if n < 2 || n > 64 || n%2 != 0 {
			continue
		}
		u := make([]uint16, n/2-1)
		for j := range u {
			u[j] = le.Uint16(p[j*2:])
		}
		name := string(utf16.Decode(u))
		v := entry{le.Uint32(p[116:]), le.Uint64(p[120:])}
		if shift == 9 {
			v.size = uint64(uint32(v.size))
		}
		if p[66] == 5 {
			root = v
		}
		if p[66] == 2 && (strings.EqualFold(name, "Workbook") || strings.EqualFold(name, "Book")) {
			wb = v
			found = true
		}
	}
	if !found || wb.size == 0 || wb.size > MaxFileBytes {
		return bad()
	}
	if wb.size >= uint64(le.Uint32(raw[56:])) {
		data, e := chain(wb.start, fat, sector, len(raw))
		if e != nil {
			return nil, e
		}
		if uint64(len(data)) < wb.size {
			return bad()
		}
		return data[:wb.size], nil
	}
	if root.size > uint64(len(raw)) {
		return bad()
	}
	mini, e := chain(root.start, fat, sector, len(raw))
	if e != nil || uint64(len(mini)) < root.size {
		return bad()
	}
	mini = mini[:root.size]
	mf, e := chain(le.Uint32(raw[60:]), fat, sector, len(raw))
	if e != nil {
		return nil, e
	}
	if uint64(len(mf)) != uint64(le.Uint32(raw[64:]))*uint64(ss) {
		return bad()
	}
	mft := make([]uint32, len(mf)/4)
	for i := range mft {
		mft[i] = le.Uint32(mf[i*4:])
	}
	getMini := func(i uint32) []byte {
		n := uint64(i) * 64
		if n+64 > uint64(len(mini)) {
			return nil
		}
		return mini[n : n+64]
	}
	data, e := chain(wb.start, mft, getMini, len(raw))
	if e != nil {
		return nil, e
	}
	if uint64(len(data)) < wb.size {
		return bad()
	}
	return data[:wb.size], nil
}

type biffRec struct {
	typ    uint16
	data   []byte
	offset int
}

func biffRecords(raw []byte, start int) ([]biffRec, error) {
	if start < 0 || start >= len(raw) {
		return nil, errors.New("XLS 工作表偏移无效")
	}
	var out []biffRec
	for i := start; i+4 <= len(raw); {
		t, n := le.Uint16(raw[i:]), int(le.Uint16(raw[i+2:]))
		if i+4+n > len(raw) {
			return nil, errors.New("XLS 记录截断")
		}
		out = append(out, biffRec{t, raw[i+4 : i+4+n], i})
		i += 4 + n
		if t == 0x000a {
			return out, nil
		}
		if len(out) > 1000000 {
			return nil, errors.New("XLS 记录过多")
		}
	}
	return nil, errors.New("XLS 缺少 EOF")
}

// SST uses CONTINUE records; a continuation flag occurs only when characters span records.
type sstReader struct {
	parts  [][]byte
	p, off int
}

func (r *sstReader) take(n int) ([]byte, error) {
	if n < 0 || n > MaxFileBytes {
		return nil, errors.New("XLS 字符串长度超限")
	}
	out := make([]byte, 0, min(n, 1024))
	for n > 0 {
		for r.p < len(r.parts) && r.off == len(r.parts[r.p]) {
			r.p++
			r.off = 0
		}
		if r.p >= len(r.parts) {
			return nil, errors.New("XLS 字符串表截断")
		}
		k := min(n, len(r.parts[r.p])-r.off)
		out = append(out, r.parts[r.p][r.off:r.off+k]...)
		r.off += k
		n -= k
	}
	return out, nil
}
func (r *sstReader) unicode(n int, flag byte) (string, error) {
	wide := flag&1 != 0
	rich, ext := 0, 0
	if flag&8 != 0 {
		p, e := r.take(2)
		if e != nil {
			return "", e
		}
		rich = int(le.Uint16(p))
	}
	if flag&4 != 0 {
		p, e := r.take(4)
		if e != nil {
			return "", e
		}
		if le.Uint32(p) > MaxFileBytes {
			return "", errors.New("XLS 扩展字符串超限")
		}
		ext = int(le.Uint32(p))
	}
	u := make([]uint16, 0, n)
	for len(u) < n {
		if r.p >= len(r.parts) {
			return "", errors.New("XLS 字符串截断")
		}
		if r.off == len(r.parts[r.p]) {
			r.p++
			r.off = 0
			if r.p >= len(r.parts) || len(r.parts[r.p]) == 0 {
				return "", errors.New("XLS CONTINUE 损坏")
			}
			wide = r.parts[r.p][0]&1 != 0
			r.off = 1
		}
		size := 1
		if wide {
			size = 2
		}
		if r.off+size > len(r.parts[r.p]) {
			return "", errors.New("XLS Unicode 字符跨记录截断")
		}
		p := r.parts[r.p][r.off : r.off+size]
		r.off += size
		v := uint16(p[0])
		if wide {
			v = le.Uint16(p)
		}
		u = append(u, v)
	}
	if _, e := r.take(rich*4 + ext); e != nil {
		return "", e
	}
	return string(utf16.Decode(u)), nil
}
func biffString(p []byte, short bool) (string, error) {
	nbytes := 2
	if short {
		nbytes = 1
	}
	if len(p) < nbytes+1 {
		return "", errors.New("XLS 字符串截断")
	}
	n := int(p[0])
	if !short {
		n = int(le.Uint16(p))
	}
	r := sstReader{parts: [][]byte{p[nbytes+1:]}}
	return r.unicode(n, p[nbytes])
}
func readSST(parts [][]byte) ([]string, error) {
	r := sstReader{parts: parts}
	h, e := r.take(8)
	if e != nil {
		return nil, e
	}
	n := le.Uint32(h[4:])
	if n > maxTableCells {
		return nil, errors.New("XLS 共享字符串过多")
	}
	v := make([]string, 0, n)
	for i := uint32(0); i < n; i++ {
		p, e := r.take(3)
		if e != nil {
			return nil, e
		}
		s, e := r.unicode(int(le.Uint16(p)), p[2])
		if e != nil {
			return nil, e
		}
		v = append(v, s)
	}
	return v, nil
}
func rkNumber(v uint32) string {
	var f float64
	if v&2 != 0 {
		f = float64(int32(v) >> 2)
	} else {
		f = math.Float64frombits(uint64(v&0xfffffffc) << 32)
	}
	if v&1 != 0 {
		f /= 100
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}
func biffNumber(p []byte) string {
	return strconv.FormatFloat(math.Float64frombits(le.Uint64(p)), 'g', -1, 64)
}
func parseXLS(b *Book, raw []byte) error {
	w, e := cfbWorkbook(raw)
	if e != nil {
		return e
	}
	recs, e := biffRecords(w, 0)
	if e != nil {
		return e
	}
	if len(recs) < 2 || recs[0].typ != 0x0809 || len(recs[0].data) < 4 || le.Uint16(recs[0].data) != 0x0600 || le.Uint16(recs[0].data[2:]) != 5 {
		return errors.New("仅支持 Excel 97–2003 BIFF8 XLS（旧版 BIFF5 请另存为 XLSX）")
	}
	type bound struct {
		name   string
		offset int
		hidden bool
	}
	var sheets []bound
	var sst []string
	var xf []uint16
	formats := map[uint16]string{14: "m/d/yy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy", 18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yy h:mm", 9: "0%", 10: "0.00%"}
	date1904 := false
	for i, r := range recs {
		p := r.data
		switch r.typ {
		case 0x002f:
			return errors.New("加密 XLS 不支持，请先解密")
		case 0x0085:
			if len(p) < 8 {
				return errors.New("XLS 工作表记录损坏")
			}
			if p[5] != 0 {
				return errors.New("XLS 含非普通工作表（图表/宏表），请另存为 XLSX 或 CSV")
			}
			name, e := biffString(p[6:], true)
			if e != nil {
				return e
			}
			sheets = append(sheets, bound{name, int(le.Uint32(p)), p[4] != 0})
		case 0x00fc:
			parts := [][]byte{p}
			for j := i + 1; j < len(recs) && recs[j].typ == 0x003c; j++ {
				parts = append(parts, recs[j].data)
			}
			sst, e = readSST(parts)
			if e != nil {
				return e
			}
		case 0x00e0:
			if len(p) >= 4 {
				xf = append(xf, le.Uint16(p[2:]))
			}
		case 0x041e:
			if len(p) >= 5 {
				s, e := biffString(p[2:], false)
				if e != nil {
					return e
				}
				formats[le.Uint16(p)] = s
			}
		case 0x0022:
			if len(p) >= 2 {
				date1904 = le.Uint16(p) != 0
			}
		}
	}
	if len(sheets) > 128 {
		return errors.New("最多128个工作表")
	}
	b.Date1904 = date1904
	b.Notes = []string{fmt.Sprintf("BIFF8 read-only. Numeric values are raw; dates use date1904=%v. Formula tokens are not evaluated or decoded; cached values may be missing or stale. Merged cells retain coordinates. Macros are never executed.", date1904)}
	for _, bs := range sheets {
		rs, e := biffRecords(w, bs.offset)
		if e != nil {
			return e
		}
		if len(rs) == 0 || rs[0].typ != 0x0809 || len(rs[0].data) < 4 || le.Uint16(rs[0].data[2:]) != 0x10 {
			return errors.New("XLS 工作表 BOF 无效")
		}
		s := Sheet{Name: bs.name, Hidden: bs.hidden}
		pending := -1
		for _, r := range rs {
			p := r.data
			if pending >= 0 && r.typ != 0x0207 {
				return errors.New("XLS 公式字符串缓存缺失")
			}
			if r.typ == 0x0207 && pending >= 0 {
				v, e := biffString(p, false)
				if e != nil {
					return e
				}
				s.Cells[pending].Value = v
				s.Cells[pending].Kind = "text"
				pending = -1
				continue
			}
			if r.typ == 0x00e5 {
				if len(p) < 2 || len(p) < 2+int(le.Uint16(p))*8 {
					return errors.New("XLS 合并区域记录损坏")
				}
				for j := 0; j < int(le.Uint16(p)); j++ {
					a := p[2+j*8:]
					s.Merges = append(s.Merges, fmt.Sprintf("%s%d:%s%d", ColumnName(int(le.Uint16(a[4:]))+1), int(le.Uint16(a))+1, ColumnName(int(le.Uint16(a[6:]))+1), int(le.Uint16(a[2:]))+1))
				}
				continue
			}
			switch r.typ {
			case 0x0203, 0x027e, 0x00fd, 0x0204, 0x0205, 0x0006, 0x00bd, 0x00d6:
			default:
				continue
			}
			if len(p) < 6 {
				return errors.New("XLS 单元格记录截断")
			}
			v := Cell{Row: int(le.Uint16(p)) + 1, Col: int(le.Uint16(p[2:])) + 1}
			style := func(i uint16) string {
				if int(i) < len(xf) {
					return formats[xf[i]]
				}
				return ""
			}
			v.Style = style(le.Uint16(p[4:]))
			switch r.typ {
			case 0x0203:
				if len(p) < 14 {
					return errors.New("XLS NUMBER 截断")
				}
				v.Value = biffNumber(p[6:])
				v.Kind = "number"
			case 0x027e:
				if len(p) < 10 {
					return errors.New("XLS RK 截断")
				}
				v.Value = rkNumber(le.Uint32(p[6:]))
				v.Kind = "number"
			case 0x00bd:
				if len(p) < 12 || (len(p)-6)%6 != 0 {
					return errors.New("XLS MULRK 截断")
				}
				n := (len(p) - 6) / 6
				if int(le.Uint16(p[len(p)-2:])) != v.Col+n-2 {
					return errors.New("XLS MULRK 范围无效")
				}
				for j := 0; j < n; j++ {
					x := p[4+j*6:]
					cell := Cell{Row: v.Row, Col: v.Col + j, Value: rkNumber(le.Uint32(x[2:])), Kind: "number", Style: style(le.Uint16(x))}
					if e = b.add(&s, cell); e != nil {
						return e
					}
				}
				continue
			case 0x00fd:
				if len(p) < 10 || uint64(le.Uint32(p[6:])) >= uint64(len(sst)) {
					return errors.New("XLS SST 索引无效")
				}
				v.Value = sst[le.Uint32(p[6:])]
				v.Kind = "text"
			case 0x0204, 0x00d6:
				v.Value, e = biffString(p[6:], false)
				if e != nil {
					return e
				}
				v.Kind = "text"
			case 0x0205:
				if len(p) < 8 {
					return errors.New("XLS BOOLERR 截断")
				}
				v.Value = strconv.Itoa(int(p[6]))
				v.Kind = "boolean"
				if p[7] != 0 {
					v.Kind = "error"
				}
			case 0x0006:
				if len(p) < 22 {
					return errors.New("XLS FORMULA 截断")
				}
				v.Formula = "[BIFF formula tokens not decoded]"
				if p[12] == 255 && p[13] == 255 {
					switch p[6] {
					case 0:
						pending = len(s.Cells)
						v.Kind = "formula_string_pending"
					case 1:
						v.Value = strconv.Itoa(int(p[8]))
						v.Kind = "boolean"
					case 2:
						v.Value = strconv.Itoa(int(p[8]))
						v.Kind = "error"
					case 3:
						v.Kind = "formula_empty"
					default:
						return errors.New("XLS 公式缓存类型未知")
					}
				} else {
					v.Kind = "number"
					v.Value = biffNumber(p[6:])
				}
			}
			if e = b.add(&s, v); e != nil {
				return e
			}
		}
		if pending >= 0 {
			return errors.New("XLS 公式字符串缓存缺失")
		}
		b.Sheets = append(b.Sheets, s)
	}
	return nil
}

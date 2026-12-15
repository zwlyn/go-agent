package spreadsheet

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"strings"
)

//go:embed gbk-map.bin
var gbkMap []byte

func decodeGBK(raw []byte) (string, string, error) {
	m := gbkMap
	var s strings.Builder
	for i := 0; i < len(raw); i++ {
		a := raw[i]
		if a < 128 {
			s.WriteByte(a)
			continue
		}
		if i+1 >= len(raw) || a < 0x81 || a > 0xfe {
			return "", "", errors.New("CSV 编码无法识别，请另存为 UTF-8")
		}
		i++
		b := raw[i]
		if b < 0x40 || b == 0x7f || b > 0xfe {
			return "", "", errors.New("CSV 编码无法识别，请另存为 UTF-8")
		}
		j := int(b) - 0x40
		if b > 0x7f {
			j--
		}
		k := (int(a-0x81)*190 + j) * 2
		v := binary.LittleEndian.Uint16(m[k:])
		if v == 0 {
			return "", "", errors.New("CSV 含无效 GBK 字符，请另存为 UTF-8")
		}
		s.WriteRune(rune(v))
	}
	return s.String(), "GBK (fallback)", nil
}

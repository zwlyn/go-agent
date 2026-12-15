package spreadsheet

import (
	"math/big"
	"strconv"
	"strings"
	"time"
)

// Canonical preview, not a full Excel format renderer. Never changes raw Value.
func Display(c Cell, date1904 bool) string {
	if c.Kind != "number" || c.Value == "" || c.Style == "" {
		return ""
	}
	switch c.Style {
	case "0%", "0.00%":
		v, ok := ParseDecimal(c.Value)
		if !ok {
			return ""
		}
		v.Mul(v, big.NewRat(100, 1))
		digits := 0
		if c.Style == "0.00%" {
			digits = 2
		}
		return v.FloatString(digits) + "%"
	}
	switch c.Style {
	case "m/d/yy", "d-mmm-yy", "d-mmm", "mmm-yy", "m/d/yy h:mm":
	default:
		return ""
	}
	v, e := strconv.ParseFloat(c.Value, 64)
	if e != nil || v < 0 || v > 2958465 {
		return ""
	}
	day := int(v)
	base := time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	if date1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else {
		if day == 60 {
			if strings.Contains(c.Style, "h:mm") {
				return ""
			}
			return "1900-02-29 (Excel serial 60)"
		}
		if day > 60 {
			day--
		}
	}
	d := base.AddDate(0, 0, day)
	if strings.Contains(c.Style, "h:mm") {
		d = d.Add(time.Duration((v - float64(int(v))) * float64(24*time.Hour)))
		return d.Format("2006-01-02 15:04")
	}
	return d.Format("2006-01-02")
}

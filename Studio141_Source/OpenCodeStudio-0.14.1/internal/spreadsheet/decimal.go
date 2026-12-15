package spreadsheet

import (
	"math/big"
	"regexp"
	"strings"
)

var decimalPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]{1,3})?$`)

func ParseDecimal(v string) (*big.Rat, bool) {
	v = strings.TrimSpace(v)
	if len(v) > 100 || !decimalPattern.MatchString(v) {
		return nil, false
	}
	return new(big.Rat).SetString(v)
}
func DecimalString(r *big.Rat) string {
	if r == nil {
		return ""
	}
	den := new(big.Int).Set(r.Denom())
	two, five := big.NewInt(2), big.NewInt(5)
	rem := new(big.Int)
	a, b := 0, 0
	for den.Bit(0) == 0 {
		den.Div(den, two)
		a++
	}
	for {
		q := new(big.Int)
		q.QuoRem(den, five, rem)
		if rem.Sign() != 0 {
			break
		}
		den = q
		b++
	}
	if den.Cmp(big.NewInt(1)) != 0 {
		return r.RatString()
	}
	places := max(a, b)
	return r.FloatString(places)
}

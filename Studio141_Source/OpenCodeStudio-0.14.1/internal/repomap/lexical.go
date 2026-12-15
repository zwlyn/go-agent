package repomap

import (
	"strings"
	"unicode"
)

// identifierParts segments camel/Pascal case, acronyms and separated names.
func identifierParts(s string) []string {
	r := []rune(s)
	start := 0
	var out []string
	emit := func(end int) {
		if end > start {
			out = append(out, strings.ToLower(string(r[start:end])))
		}
	}
	for i, x := range r {
		if !unicode.IsLetter(x) && !unicode.IsDigit(x) {
			emit(i)
			start = i + 1
			continue
		}
		if i <= start {
			continue
		}
		prev := r[i-1]
		if unicode.IsUpper(x) && (unicode.IsLower(prev) || unicode.IsDigit(prev) || unicode.IsUpper(prev) && i+1 < len(r) && unicode.IsLower(r[i+1])) {
			emit(i)
			start = i
		}
	}
	emit(len(r))
	return out
}

// compoundMatch requires full coverage by at least two distinct query terms.
func compoundMatch(name string, terms map[string]bool) bool {
	parts := identifierParts(name)
	seen := map[string]bool{}
	for _, p := range parts {
		if len([]rune(p)) < 2 || !terms[p] {
			return false
		}
		seen[p] = true
	}
	return len(seen) >= 2
}

package queries

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// IsJSSpace is JavaScript's WhiteSpace and LineTerminator: what \s, trim()
// and Number() treat as space.
func IsJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// TrimJS is JavaScript's String.prototype.trim.
func TrimJS(s string) string { return strings.TrimFunc(s, IsJSSpace) }

var (
	decimalRe = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$`)
	radixRe   = regexp.MustCompile(`^0([xXoObB])([0-9a-fA-F]+)$`)
)

// Num is JavaScript's Number(s) for a string: ok is false when the result is
// NaN. Empty or blank text is 0.
func Num(s string) (float64, bool) {
	s = TrimJS(s)
	switch {
	case s == "":
		return 0, true
	case s == "Infinity" || s == "+Infinity":
		return math.Inf(1), true
	case s == "-Infinity":
		return math.Inf(-1), true
	case decimalRe.MatchString(s):
		v, err := strconv.ParseFloat(s, 64)
		if err != nil && !strings.Contains(err.Error(), "range") {
			return 0, false
		}
		return v, true
	}
	if m := radixRe.FindStringSubmatch(s); m != nil {
		base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[m[1][0]]
		v, err := strconv.ParseUint(m[2], base, 64)
		if err != nil {
			return 0, false
		}
		return float64(v), true
	}
	return 0, false
}

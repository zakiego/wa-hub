// Package jsstr measures and cuts strings the way JavaScript's .length and
// .slice do, in UTF-16 code units, so a limit ported from Node cuts the same
// text in the same place.
package jsstr

import "unicode/utf8"

// units is the UTF-16 length of r. An invalid byte decodes to U+FFFD, one unit.
func units(r rune) int {
	if r >= 0x10000 && r <= utf8.MaxRune {
		return 2
	}
	return 1
}

// Len is s.length in JavaScript.
func Len(s string) int {
	n := 0
	for _, r := range s {
		n += units(r)
	}
	return n
}

// Slice is s.slice(start, end) in JavaScript: negative indexes count from the
// end and both are clamped to the string. Where JS would split a surrogate
// pair, Slice leaves the whole character out instead, since Go strings can't
// hold half of one.
func Slice(s string, start, end int) string {
	n := Len(s)
	start, end = clamp(start, n), clamp(end, n)
	if start >= end {
		return ""
	}
	from, to := -1, len(s)
	pos := 0
	for i, r := range s {
		u := units(r)
		if from < 0 && pos >= start {
			from = i
		}
		if pos+u > end {
			to = i
			break
		}
		pos += u
	}
	if from < 0 || from >= to {
		return ""
	}
	return s[from:to]
}

func clamp(i, n int) int {
	if i < 0 {
		i += n
		if i < 0 {
			return 0
		}
	}
	if i > n {
		return n
	}
	return i
}

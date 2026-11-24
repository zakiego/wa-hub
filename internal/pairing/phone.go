package pairing

import (
	"errors"
	"strings"
)

// ErrPhone is a number NormalizePhone can't read.
var ErrPhone = errors.New("phone number must be 8 to 15 digits with the country code, or start with 0 for Indonesia")

// NormalizePhone turns a number as people type it into the digits WhatsApp
// wants: the country code, no plus, no leading zero. "0851-2345-6789",
// "+62 851 2345 6789", "851 2345 6789" and "6285123456789" all become
// "6285123456789". A leading 0 is Indonesia's trunk prefix and a bare
// leading 8 an Indonesian mobile without it (every account here is
// Indonesian); a leading 00 is the international prefix, and a + keeps the
// digits as typed. Spaces, dashes, dots and
// brackets are dropped; any other character is refused rather than guessed.
// web/src/lib/phone.ts mirrors this for the form's preview.
func NormalizePhone(s string) (string, error) {
	s = strings.TrimSpace(s)
	plus := strings.HasPrefix(s, "+")
	s = strings.TrimPrefix(s, "+")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')' || r == ' ':
		default:
			return "", ErrPhone
		}
	}
	d := b.String()
	switch {
	case plus:
	case strings.HasPrefix(d, "00"):
		d = d[2:]
	case strings.HasPrefix(d, "0"):
		d = "62" + d[1:]
	case strings.HasPrefix(d, "8"):
		// An Indonesian mobile typed without its 0 (851...). Other numbers
		// starting with 8 (852 Hong Kong, ...) take a +.
		d = "62" + d
	}
	if len(d) < 8 || len(d) > 15 || d[0] == '0' {
		return "", ErrPhone
	}
	return d, nil
}

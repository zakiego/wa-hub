package accounts

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Conflict is why an account can't join a set: its id, database or bucket is
// taken.
func Conflict(a Account, existing []Account) error {
	for _, o := range existing {
		switch {
		case o.ID == a.ID:
			return fmt.Errorf("accounts: duplicate id %s", a.ID)
		case o.Database == a.Database:
			return fmt.Errorf("accounts: database %s is used twice", a.Database)
		case o.Bucket == a.Bucket:
			return fmt.Errorf("accounts: bucket %s is used twice", a.Bucket)
		}
	}
	return nil
}

var (
	slugDropRe   = regexp.MustCompile(`[^a-z0-9]+`)
	slugSuffixRe = regexp.MustCompile(`-[0-9]+$`)
)

// Slug turns a label into an account id: lowercase letters, digits and
// single dashes, at most 32 characters. It is "" when the label has none of
// those.
func Slug(label string) string {
	s := strings.ToLower(label)
	s = slugDropRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "-")
	}
	return s
}

// FreeID is base, or base-2, base-3 and so on, whichever taken says is free
// first. The suffix shortens base so the id stays within 32 characters.
func FreeID(base string, taken func(id string) bool) string {
	if !taken(base) {
		return base
	}
	stem := slugSuffixRe.ReplaceAllString(base, "")
	if stem == "" {
		stem = base
	}
	for n := 2; ; n++ {
		suffix := "-" + strconv.Itoa(n)
		s := stem
		if len(s)+len(suffix) > 32 {
			s = strings.TrimRight(s[:32-len(suffix)], "-")
		}
		if id := s + suffix; !taken(id) {
			return id
		}
	}
}

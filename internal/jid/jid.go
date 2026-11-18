// Package jid reads WhatsApp addresses. A person arrives either as a phone
// JID (6281234567890@s.whatsapp.net) or as a LID (123456789012345@lid), and a
// device suffix (:12) may ride along on either. Ported from src/shared/jid.ts.
package jid

import "strings"

const (
	KindPN         = "pn"
	KindLID        = "lid"
	KindGroup      = "group"
	KindBroadcast  = "broadcast"
	KindNewsletter = "newsletter"
	KindOther      = "other"
)

// Kind classifies an address by its server suffix.
func Kind(j string) string {
	switch {
	case j == "":
		return KindOther
	case strings.HasSuffix(j, "@broadcast"):
		return KindBroadcast
	case strings.HasSuffix(j, "@s.whatsapp.net"), strings.HasSuffix(j, "@c.us"):
		return KindPN
	case strings.HasSuffix(j, "@lid"):
		return KindLID
	case strings.HasSuffix(j, "@g.us"):
		return KindGroup
	case strings.HasSuffix(j, "@newsletter"):
		return KindNewsletter
	}
	return KindOther
}

// Digits is the user part without the device suffix
// (628123:4@s.whatsapp.net gives 628123), or "" when it isn't all digits.
func Digits(j string) string {
	user, _, _ := strings.Cut(j, "@")
	user, _, _ = strings.Cut(user, ":")
	if user == "" {
		return ""
	}
	for i := 0; i < len(user); i++ {
		if user[i] < '0' || user[i] > '9' {
			return ""
		}
	}
	return user
}

// PN is the phone JID for digits.
func PN(digits string) string { return digits + "@s.whatsapp.net" }

// LID is the LID JID for digits.
func LID(digits string) string { return digits + "@lid" }

// Person is the bare JID of a person (no device), or "" for anything that
// isn't one.
func Person(j string) string {
	d := Digits(j)
	if d == "" {
		return ""
	}
	switch Kind(j) {
	case KindPN:
		return PN(d)
	case KindLID:
		return LID(d)
	}
	return ""
}

// Identity splits a set of addresses for one person into its phone and LID
// digits, the first of each that it finds. Either may be "".
func Identity(jids ...string) (pn, lid string) {
	for _, j := range jids {
		switch Kind(j) {
		case KindPN:
			if pn == "" {
				pn = Digits(j)
			}
		case KindLID:
			if lid == "" {
				lid = Digits(j)
			}
		}
	}
	return pn, lid
}

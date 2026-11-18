package jid

import "testing"

func TestKindDigitsAndPerson(t *testing.T) {
	cases := []struct {
		in, kind, digits, person string
	}{
		{"628123:4@s.whatsapp.net", KindPN, "628123", "628123@s.whatsapp.net"},
		{"628123@s.whatsapp.net", KindPN, "628123", "628123@s.whatsapp.net"},
		{"628123@c.us", KindPN, "628123", "628123@s.whatsapp.net"},
		{"123456789012345@lid", KindLID, "123456789012345", "123456789012345@lid"},
		{"123456789012345:12@lid", KindLID, "123456789012345", "123456789012345@lid"},
		{"120363025246125486@g.us", KindGroup, "120363025246125486", ""},
		{"status@broadcast", KindBroadcast, "", ""},
		{"120363144038483540@newsletter", KindNewsletter, "120363144038483540", ""},
		{"abc@s.whatsapp.net", KindPN, "", ""},
		{"", KindOther, "", ""},
		{"server", KindOther, "", ""},
	}
	for _, c := range cases {
		if got := Kind(c.in); got != c.kind {
			t.Errorf("Kind(%q) = %q, want %q", c.in, got, c.kind)
		}
		if got := Digits(c.in); got != c.digits {
			t.Errorf("Digits(%q) = %q, want %q", c.in, got, c.digits)
		}
		if got := Person(c.in); got != c.person {
			t.Errorf("Person(%q) = %q, want %q", c.in, got, c.person)
		}
	}
}

func TestIdentity(t *testing.T) {
	pn, lid := Identity("", "999@lid", "628123:4@s.whatsapp.net", "628999@s.whatsapp.net", "111@lid")
	if pn != "628123" || lid != "999" {
		t.Errorf("Identity = %q, %q", pn, lid)
	}
	pn, lid = Identity("120363@g.us")
	if pn != "" || lid != "" {
		t.Errorf("Identity(group) = %q, %q", pn, lid)
	}
	if PN("1") != "1@s.whatsapp.net" || LID("1") != "1@lid" {
		t.Error("PN or LID builds the wrong JID")
	}
}

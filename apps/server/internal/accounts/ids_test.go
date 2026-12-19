package accounts

import (
	"strings"
	"testing"
)

// A fresh install has no account yet: the app starts and the dashboard adds
// the first one. A process that needs one still fails at Require.
func TestEmptyRegistryIsAllowed(t *testing.T) {
	r := mustRegistry(t, `{"accounts": []}`)
	if len(r.IDs()) != 0 {
		t.Fatalf("IDs = %v", r.IDs())
	}
	_, err := r.Require("vorneo")
	wantErr(t, err, `unknown account "vorneo"; known: $`)
}

func TestConflict(t *testing.T) {
	existing := []Account{Of("vorneo", func(a *Account) { a.Database, a.Bucket = "vorneo-wa", "vorneo-wa" }), Of("personal", nil)}
	cases := []struct {
		a    Account
		want string
	}{
		{Of("shop", nil), ""},
		{Of("personal", nil), "duplicate id"},
		{Of("x", func(a *Account) { a.Database = "vorneo-wa" }), "database vorneo-wa"},
		{Of("x", func(a *Account) { a.Bucket = "wa-personal" }), "bucket wa-personal"},
	}
	for _, c := range cases {
		err := Conflict(c.a, existing)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.a.ID, err)
			}
			continue
		}
		wantErr(t, err, c.want)
	}
}

func TestSlugAndFreeID(t *testing.T) {
	cases := map[string]string{
		"Toko Banjar":  "toko-banjar",
		"  CS #2 ":     "cs-2",
		"Rumah--Makan": "rumah-makan",
		"日本":           "",
		"a very long label that keeps going past the limit": "a-very-long-label-that-keeps-goi",
	}
	for in, want := range cases {
		got := Slug(in)
		if got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
		if got != "" && !IDRe.MatchString(got) {
			t.Errorf("Slug(%q) = %q, not a valid id", in, got)
		}
	}
	taken := map[string]bool{"shop": true, "shop-2": true}
	if got := FreeID("shop", func(id string) bool { return taken[id] }); got != "shop-3" {
		t.Errorf("FreeID = %s", got)
	}
	if got := FreeID("shop-2", func(id string) bool { return taken[id] }); got != "shop-3" {
		t.Errorf("FreeID from a numbered id = %s", got)
	}
	long := strings.Repeat("x", 32)
	got := FreeID(long, func(id string) bool { return id == long })
	if got != strings.Repeat("x", 30)+"-2" || !IDRe.MatchString(got) {
		t.Errorf("FreeID(long) = %s", got)
	}
}

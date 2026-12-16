package accounts

import (
	"os"
	"path/filepath"
	"reflect"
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

func lookup(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestAddedPath(t *testing.T) {
	cases := []struct {
		vars map[string]string
		want string
	}{
		{nil, "/data/accounts.added.json"},
		{map[string]string{"DATA_DIR": "/srv/wa"}, "/srv/wa/accounts.added.json"},
		{map[string]string{"DATA_DIR": "data"}, "/repo/data/accounts.added.json"},
		{map[string]string{"DATA_DIR": "/srv/wa", "WA_HUB_ADDED_ACCOUNTS": "/etc/added.json"}, "/etc/added.json"},
		{map[string]string{"WA_HUB_ADDED_ACCOUNTS": "added.json"}, "/repo/added.json"},
	}
	for _, c := range cases {
		if got := AddedPath(lookup(c.vars), "/repo"); got != c.want {
			t.Errorf("AddedPath(%v) = %s, want %s", c.vars, got, c.want)
		}
	}
}

// Load merges the added file after accounts.json and marks its accounts.
func TestLoadMergesAddedAccounts(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "accounts.json"), `{"accounts": [{"id": "vorneo"}]}`)
	getenv := lookup(map[string]string{"DATA_DIR": dir})

	// No added file yet: just the file's accounts.
	r, err := Load(getenv, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.IDs(), []string{"vorneo"}) {
		t.Fatalf("IDs = %v", r.IDs())
	}

	f := NewAddedFile(AddedPath(getenv, dir))
	shop := Of("shop", func(a *Account) { a.Label = "Toko"; a.Policy.Media = MediaOnDemand; a.Policy.Send = true })
	if err := f.Add(shop, nil); err != nil {
		t.Fatal(err)
	}
	r, err = Load(getenv, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.IDs(), []string{"vorneo", "shop"}) {
		t.Fatalf("IDs = %v", r.IDs())
	}
	v, _ := r.Get("vorneo")
	got, _ := r.Get("shop")
	if v.Added || !got.Added {
		t.Errorf("added: vorneo %t, shop %t", v.Added, got.Added)
	}
	got.Added = false
	if !reflect.DeepEqual(got, shop) {
		t.Errorf("shop round trip = %+v, want %+v", got, shop)
	}

	// An added account that clashes with the file is an error at boot.
	write(t, filepath.Join(dir, "accounts.json"), `{"accounts": [{"id": "vorneo"}, {"id": "shop"}]}`)
	_, err = Load(getenv, dir)
	wantErr(t, err, `duplicate id shop`)
}

func TestAddedFileAddRemoveAndAtomicSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "accounts.added.json")
	f := NewAddedFile(path)
	if list, err := f.Load(); err != nil || len(list) != 0 {
		t.Fatalf("missing file = %v, %v", list, err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if err := f.Add(Of(id, nil), nil); err != nil {
			t.Fatal(err)
		}
	}
	// check sees what the file holds, and its error stops the write.
	err := f.Add(Of("b", nil), func(existing []Account) error { return Conflict(Of("b", nil), existing) })
	wantErr(t, err, `duplicate id b`)
	ok, err := f.Remove("b")
	if err != nil || !ok {
		t.Fatalf("Remove = %t, %v", ok, err)
	}
	if ok, _ := f.Remove("b"); ok {
		t.Error("removed b twice")
	}
	list, err := f.Load()
	if err != nil {
		t.Fatal(err)
	}
	if ids := idsOf(list); !reflect.DeepEqual(ids, []string{"a", "c"}) {
		t.Errorf("ids = %v", ids)
	}
	// Written whole: no temp file is left beside it, and the result parses
	// as a registry of its own.
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("files beside it: %v", entries)
	}
	b, _ := os.ReadFile(path)
	if _, err := ParseRegistry(b); err != nil {
		t.Errorf("saved file doesn't parse: %v\n%s", err, b)
	}
	if strings.Contains(string(b), "Added") || strings.Contains(string(b), `"added"`) {
		t.Errorf("the added mark leaked into the file:\n%s", b)
	}
	// Removing the last one leaves an empty list, not a broken file.
	f.Remove("a")
	f.Remove("c")
	if list, err := f.Load(); err != nil || len(list) != 0 {
		t.Fatalf("emptied file = %v, %v", list, err)
	}
}

func TestBadAddedFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.added.json")
	write(t, path, `{"accounts": [{"id": "Shop"}]}`)
	_, err := NewAddedFile(path).Load()
	wantErr(t, err, `added accounts .*lowercase`)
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
		{Account{ID: SupervisorID}, "reserved"},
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

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func idsOf(list []Account) []string {
	ids := make([]string, len(list))
	for i, a := range list {
		ids[i] = a.ID
	}
	return ids
}

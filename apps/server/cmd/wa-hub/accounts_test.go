package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runAccountsIn(t *testing.T, dir, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runAccounts(context.Background(), args, env(nil), dir, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

// The old accounts.json moves into hub.db once: kept in Lumbung, as that file
// meant, and skipped the second time.
func TestAccountsImportAndList(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "accounts.json")
	os.WriteFile(file, []byte(`{"accounts":[
		{"id":"vorneo","label":"Vorneo","database":"vorneo-wa","bucket":"vorneo-wa","policy":{"media":"on-demand","send":true}},
		{"id":"personal","label":"Personal"},
		{"id":"shop","lumbung":false}
	]}`), 0o644)
	code, out, errb := runAccountsIn(t, dir, "", "import", "accounts.json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	for _, want := range []string{"vorneo: added (lumbung vorneo-wa)", "personal: added (lumbung wa-personal)", "shop: added (local files)"} {
		if !strings.Contains(out, want) {
			t.Errorf("out lacks %q:\n%s", want, out)
		}
	}
	code, out, _ = runAccountsIn(t, dir, "", "import", file)
	if code != 0 || strings.Count(out, "already in hub.db, skipped") != 3 {
		t.Errorf("second import: %d %s", code, out)
	}
	code, out, _ = runAccountsIn(t, dir, "", "list")
	if code != 0 || out != "vorneo vorneo-wa\npersonal wa-personal\nshop\n" {
		t.Errorf("list: %d %q", code, out)
	}
	code, out, _ = runAccountsIn(t, dir, "", "list", "--lumbung")
	if code != 0 || out != "vorneo vorneo-wa\npersonal wa-personal\n" {
		t.Errorf("list --lumbung: %d %q", code, out)
	}
	reg, err := loadRegistry(context.Background(), env(nil), dir)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := reg.Get("vorneo"); !v.Policy.Send || v.Policy.Media != "on-demand" || v.Label != "Vorneo" {
		t.Errorf("vorneo %+v", v)
	}
}

func TestAccountsImportFromStdinAndLocal(t *testing.T) {
	dir := t.TempDir()
	code, out, errb := runAccountsIn(t, dir, `{"accounts":[{"id":"toko"}]}`, "import", "--local", "-")
	if code != 0 || !strings.Contains(out, "toko: added (local files)") {
		t.Fatalf("exit %d: %s %s", code, out, errb)
	}
}

func TestAccountsRefusals(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{nil, {"nope"}, {"import"}, {"list", "--x"}, {"import", "a", "b"}} {
		if code, _, errb := runAccountsIn(t, dir, "", args...); code != 1 || !strings.Contains(errb, "usage: wa-hub accounts") {
			t.Errorf("%v: %d %q", args, code, errb)
		}
	}
	code, _, errb := runAccountsIn(t, dir, `{"accounts":[{"id":"Bad"}]}`, "import", "-")
	if code != 1 || !strings.Contains(errb, "lowercase") {
		t.Errorf("bad id: %d %q", code, errb)
	}
	code, _, errb = runAccountsIn(t, dir, `{"accounts":[{"id":"a","database":"x"},{"id":"b","database":"x"}]}`, "import", "-")
	if code != 1 || !strings.Contains(errb, "database x is used twice") {
		t.Errorf("clash: %d %q", code, errb)
	}
}

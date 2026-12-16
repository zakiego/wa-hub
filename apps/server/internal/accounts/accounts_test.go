package accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
)

func mustRegistry(t *testing.T, js string) *Registry {
	t.Helper()
	r, err := ParseRegistry([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wantErr(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one matching %q", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %q does not match %q", err, pattern)
	}
}

func mustAccount(t *testing.T, a Account, err error) Account {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Node: "fills in defaults that copy vorneo's wa-inbox".
func TestFillsInDefaults(t *testing.T) {
	r := mustRegistry(t, `{"accounts": [
		{"id": "vorneo", "label": "Vorneo", "database": "vorneo-wa", "bucket": "vorneo-wa"},
		{"id": "personal", "label": "Personal", "policy": {"media": "on-demand"}}
	]}`)
	v, err := r.Require("vorneo")
	v = mustAccount(t, v, err)
	if v.Database != "vorneo-wa" || v.Bucket != "vorneo-wa" {
		t.Errorf("vorneo database/bucket = %s/%s", v.Database, v.Bucket)
	}
	if !reflect.DeepEqual(v.Policy, DefaultPolicy) {
		t.Errorf("vorneo policy = %+v, want %+v", v.Policy, DefaultPolicy)
	}
	p, err := r.Require("personal")
	p = mustAccount(t, p, err)
	if p.Database != "wa-personal" || p.Bucket != "wa-personal" {
		t.Errorf("personal database/bucket = %s/%s", p.Database, p.Bucket)
	}
	if p.Policy.Media != "on-demand" || !p.Policy.Groups {
		t.Errorf("personal policy = %+v", p.Policy)
	}
	if got := r.IDs(); !reflect.DeepEqual(got, []string{"vorneo", "personal"}) {
		t.Errorf("IDs = %v", got)
	}
}

// Node: "refuses an unknown account instead of assuming one".
func TestRefusesUnknownAccount(t *testing.T) {
	r := mustRegistry(t, `{"accounts": [{"id": "vorneo"}]}`)
	_, err := r.Require("")
	wantErr(t, err, `unknown account null`)
	_, err = r.Require("personal")
	wantErr(t, err, `unknown account "personal"; known: vorneo`)
}

// Node: "never lets two accounts share a database or a bucket".
func TestNoSharedDatabaseOrBucket(t *testing.T) {
	cases := []struct{ js, pattern string }{
		{`{"accounts": [{"id": "a", "database": "x"}, {"id": "b", "database": "x"}]}`, `database x is used twice`},
		{`{"accounts": [{"id": "a", "bucket": "x"}, {"id": "b", "bucket": "x"}]}`, `bucket x is used twice`},
		{`{"accounts": [{"id": "a"}, {"id": "a"}]}`, `duplicate id a`},
		{`{"accounts": [{"id": "added"}]}`, `reserved`},
	}
	for _, c := range cases {
		_, err := ParseRegistry([]byte(c.js))
		wantErr(t, err, c.pattern)
	}
}

// Node: "checks ids, zones, hours and policy values".
func TestChecksPolicyValues(t *testing.T) {
	cases := []struct{ js, pattern string }{
		{`{"id": "Vorneo"}`, `lowercase`},
		{`{"id": "a/b"}`, `lowercase`},
		{`{"id": "x", "policy": {"timezone": "Mars/Olympus"}}`, `unknown timezone`},
		{`{"id": "x", "policy": {"businessHours": {"open": 21, "close": 8}}}`, `after open`},
		{`{"id": "x", "policy": {"quietHours": {"from": 24, "until": 6}}}`, `0 to 23`},
		{`{"id": "x", "policy": {"quietHours": {"from": 1.5, "until": 6}}}`, `whole hour`},
		{`{"id": "x", "policy": {"quietHours": {"from": 2}}}`, `quietHours.until must be a whole hour`},
		{`{"id": "x", "policy": {"media": "some"}}`, `all, on-demand or none`},
		{`{"id": "x", "policy": {"groups": "yes"}}`, `true or false`},
		{`{"id": "x", "policy": {"skip": "video"}}`, `list of media kinds`},
		{`{"id": "x", "policy": {"skip": ["videos"]}}`, `skip takes image, video, audio, document, sticker, not videos`},
		{`{"id": "x", "policy": {"transcription": "english"}}`, `language code or null`},
	}
	for _, c := range cases {
		_, err := Parse(json.RawMessage(c.js))
		wantErr(t, err, c.pattern)
	}
	a := mustParse(t, `{"id": "x", "policy": {"transcription": "id"}}`)
	if a.Policy.Transcription == nil || *a.Policy.Transcription != "id" {
		t.Errorf("transcription = %v", a.Policy.Transcription)
	}
	// A string hour reads as JS Number() reads it, and a null policy is the default.
	a = mustParse(t, `{"id": "x", "policy": {"quietHours": {"from": "22", "until": "05"}}}`)
	if a.Policy.QuietHours != (QuietHours{From: 22, Until: 5}) {
		t.Errorf("quietHours = %+v", a.Policy.QuietHours)
	}
	a = mustParse(t, `{"id": "x", "policy": {"skip": ["video", "sticker", "video"]}}`)
	if !reflect.DeepEqual(a.Policy.Skip, []string{"video", "sticker"}) {
		t.Errorf("skip = %v", a.Policy.Skip)
	}
	if got := Of("x", func(a *Account) { a.Policy.Skip = []string{"video"} }); !reflect.DeepEqual(got.Policy.Skip, []string{"video"}) {
		t.Errorf("Of skip = %v", got.Policy.Skip)
	}
	a = mustParse(t, `{"id": "x", "policy": null}`)
	if !reflect.DeepEqual(a.Policy, DefaultPolicy) {
		t.Errorf("null policy = %+v", a.Policy)
	}
	if got := Of("x", func(a *Account) { a.Policy.Media = MediaNone }); got.Policy.Media != MediaNone || got.Database != "wa-x" {
		t.Errorf("Of = %+v", got)
	}
}

// Node: "loads from WA_HUB_ACCOUNTS and fails loudly when the file is missing".
func TestLoadFromVariableAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "accts.json")
	if err := os.WriteFile(file, []byte(`{"accounts": [{"id": "vorneo"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"WA_HUB_ACCOUNTS": file}
	r, err := Load(func(k string) string { return vars[k] }, "/nowhere")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.IDs(); !reflect.DeepEqual(got, []string{"vorneo"}) {
		t.Errorf("IDs = %v", got)
	}
	_, err = Load(func(string) string { return "" }, dir)
	wantErr(t, err, `accounts\.json not found`)
}

// Node: "ships an accounts.json that parses".
func TestShippedAccountsJSONParses(t *testing.T) {
	r, err := Load(func(string) string { return "" }, filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	v, err := r.Require("vorneo")
	if v = mustAccount(t, v, err); v.Database != "vorneo-wa" || v.Bucket != "vorneo-wa" {
		t.Errorf("vorneo database/bucket = %s/%s", v.Database, v.Bucket)
	}
	p, err := r.Require("personal")
	p = mustAccount(t, p, err)
	for _, a := range []Account{v, p} {
		if a.Policy.Media != "on-demand" || !reflect.DeepEqual(a.Policy.Skip, []string{"video"}) {
			t.Errorf("%s media = %s, skip = %v", a.ID, a.Policy.Media, a.Policy.Skip)
		}
	}
}

func mustParse(t *testing.T, js string) Account {
	t.Helper()
	a, err := Parse(json.RawMessage(js))
	return mustAccount(t, a, err)
}

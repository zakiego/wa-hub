package wasocket

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
)

// The only *whatsmeow.Client methods this package may name. A method
// whatsmeow adds later is banned until someone lists it here. ConnectContext
// stands in for the plan's Connect: this whatsmeow version's Connect takes no
// context.
var allowed = map[string]bool{
	"AddEventHandler":         true,
	"Connect":                 true,
	"ConnectContext":          true,
	"Disconnect":              true,
	"IsConnected":             true,
	"PairPhone":               true,
	"SendPeerMessage":         true,
	"BuildHistorySyncRequest": true,
	"SendMediaRetryReceipt":   true,
	// The one send to a person: a text someone asked for (ADR 0009).
	"SendMessage":           true,
	"GetProfilePictureInfo": true,
	"DownloadMediaWithPath": true,
}

type use struct {
	name, fn, file string
}

// uses is every selector in this package's non-test files whose name is an
// exported *whatsmeow.Client method, with the function it sits in.
func uses(t *testing.T) []use {
	t.Helper()
	methods := map[string]bool{}
	ct := reflect.TypeOf(&whatsmeow.Client{})
	for i := range ct.NumMethod() {
		methods[ct.Method(i).Name] = true
	}
	if !methods["SendMessage"] || !methods["SendPresence"] {
		t.Fatal("reflect found no client methods")
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var out []use
	files := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files++
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			fname := "<package level>"
			if ok {
				fname = fn.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && methods[sel.Sel.Name] {
					out = append(out, use{sel.Sel.Name, fname, name})
				}
				return true
			})
		}
	}
	if files == 0 {
		t.Fatal("no source files found")
	}
	return out
}

// Node: "no source file calls a WhatsApp write method", the allowlist half.
func TestOnlyAllowedClientMethods(t *testing.T) {
	var bad []string
	for _, u := range uses(t) {
		if !allowed[u.name] {
			bad = append(bad, u.file+": "+u.fn+" uses ."+u.name)
		}
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Errorf("%s, which is not on the allowlist", b)
	}
}

// Node: "asks the phone for a media re-upload in one place only"
// (test/ingestor.test.ts:341-350), for both sends.
func TestEachSendAppearsOnceInItsRequest(t *testing.T) {
	want := map[string]string{"SendPeerMessage": "RequestHistory", "SendMediaRetryReceipt": "RequestReupload", "SendMessage": "SendText"}
	seen := map[string][]string{}
	for _, u := range uses(t) {
		if _, ok := want[u.name]; ok {
			seen[u.name] = append(seen[u.name], u.fn)
		}
	}
	for name, fn := range want {
		if got := seen[name]; len(got) != 1 || got[0] != fn {
			t.Errorf("%s appears in %v; want exactly once, in %s", name, got, fn)
		}
	}
}

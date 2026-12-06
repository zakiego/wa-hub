package guard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The whatsmeow packages that can talk to WhatsApp or hold its device
// store. Only internal/ingest/wasocket may import them. Sub-packages such as
// proto/..., types and types/events are plain data and allowed anywhere.
var clientImports = map[string]bool{
	"go.mau.fi/whatsmeow":                true,
	"go.mau.fi/whatsmeow/store/sqlstore": true,
	"go.mau.fi/whatsmeow/store":          true,
}

// Method names that write to WhatsApp. None may appear as a selector in any
// non-test file, but for the exceptions in allowedIn. The history request
// (SendPeerMessage) and the media retry receipt go to the account's own
// phone and are not on this list.
var bannedSelectors = []string{
	"SendMessage", "SendFBMessage", "SendPresence", "SendChatPresence",
	"SubscribePresence", "MarkRead", "SetForceActiveDeliveryReceipts",
	"SendAppState", "RevokeMessage", "BuildRevoke", "BuildEdit",
	"BuildReaction", "BuildPollCreation", "BuildPollVote", "Upload",
	"UploadNewsletter", "Logout", "SetStatusMessage", "SetGroupName",
	"SetGroupTopic", "SetGroupPhoto", "SetGroupAnnounce", "SetGroupLocked",
	"CreateGroup", "LeaveGroup", "JoinGroupWithLink",
	"UpdateGroupParticipants", "UpdateBlocklist", "SetPrivacySetting",
	"SetDisappearingTimer", "SetDefaultDisappearingTimer", "RejectCall",
	"FollowNewsletter", "UnfollowNewsletter", "NewsletterSendReaction",
	"NewsletterMarkViewed", "SetPassive", "DeleteMedia",
}

// The one write wa-hub makes to a person (ADR 0009): a plain text someone
// asked for, sent from this one package. Its own guard test holds it to one
// call site.
var allowedIn = map[string]string{
	"SendMessage": "internal/ingest/wasocket/",
}

// Directories that hold no Go code of ours.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "web": true, "data": true,
	"testdata": true, ".impeccable": true, "bin": true,
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

type goFile struct {
	rel  string
	file *ast.File
}

func parseAll(t *testing.T) []goFile {
	t.Helper()
	root := moduleRoot(t)
	var out []goFile
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, goFile{rel: filepath.ToSlash(rel), file: f})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("found no Go files to check")
	}
	return out
}

// Node: "read-only rule" (test/ingestor.test.ts), the import half.
func TestWhatsmeowClientStaysInOnePackage(t *testing.T) {
	for _, f := range parseAll(t) {
		if strings.HasPrefix(f.rel, "internal/ingest/wasocket/") {
			continue
		}
		for _, imp := range f.file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if clientImports[path] {
				t.Errorf("%s imports %s; only internal/ingest/wasocket may", f.rel, path)
			}
		}
	}
}

// Node: "no source file calls a WhatsApp write method" (test/ingestor.test.ts).
func TestNoWriteMethodNames(t *testing.T) {
	banned := make(map[string]bool, len(bannedSelectors))
	for _, n := range bannedSelectors {
		banned[n] = true
	}
	for _, f := range parseAll(t) {
		if strings.HasSuffix(f.rel, "_test.go") {
			continue
		}
		ast.Inspect(f.file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && banned[sel.Sel.Name] {
				if dir, ok := allowedIn[sel.Sel.Name]; ok && strings.HasPrefix(f.rel, dir) {
					return true
				}
				t.Errorf("%s uses .%s, a WhatsApp write method", f.rel, sel.Sel.Name)
			}
			return true
		})
	}
}

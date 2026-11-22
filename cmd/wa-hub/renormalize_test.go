package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

func TestRenormalizeRefusesBadArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"--apply"}, {"a", "b"}, {"a", "--force"}} {
		var out, errb bytes.Buffer
		if code := runRenormalize(context.Background(), args, env(nil), t.TempDir(), &out, &errb); code != 1 {
			t.Errorf("%v: exit %d", args, code)
		}
		if !strings.Contains(errb.String(), "usage: ACCOUNT_ID=<id> wa-hub renormalize") {
			t.Errorf("%v: %q", args, errb.String())
		}
	}
}

// An album photo stored as unsupported before the normalizer unwrapped it is
// reported by a dry run and fixed by --apply.
func TestRenormalizeAFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`{"accounts":[{"id":"vorneo"}]}`), 0o644)
	path := filepath.Join(dir, "inbox.db")
	d, err := db.Open(ctx, db.FileConfig(path), "vorneo", "vorneo")
	if err != nil {
		t.Fatal(err)
	}
	photo := w.Image(w.DMPN(false), "", 100)
	photo.Message = &waE2E.Message{AssociatedChildMessage: &waE2E.FutureProofMessage{Message: photo.Message}}
	if _, err := store.New(d, true, "all").Ingest(ctx, event.KindMessage, photo.Payload(t), 1); err != nil {
		t.Fatal(err)
	}
	d.Run(ctx, "DELETE FROM media")
	d.Run(ctx, "UPDATE messages SET type = 'unsupported'")
	d.Close()

	vars := env(map[string]string{"ACCOUNT_ID": "vorneo"})
	var out, errb bytes.Buffer
	if code := runRenormalize(ctx, []string{path}, vars, dir, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.HasSuffix(out.String(), ": 1 unsupported rows from the Go ingest checked, would change 1 (1 image), 1 with media. Dry run: pass --apply to write.\n") {
		t.Errorf("dry run: %q", out.String())
	}
	out.Reset()
	if code := runRenormalize(ctx, []string{path, "--apply"}, vars, dir, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.HasSuffix(out.String(), ": 1 unsupported rows from the Go ingest checked, changed 1 (1 image), 1 with media, 1 queued for download\n") {
		t.Errorf("apply: %q", out.String())
	}
}

package seed

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/queries"
)

const fixedNow = int64(1_795_000_000_000)

func seeded(t *testing.T, worst bool) (string, db.DB) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vorneo", "inbox.db")
	a := accounts.Of("vorneo", nil)
	if _, err := Run(ctx, Options{Account: a, Path: path, Worst: worst, Now: func() int64 { return fixedNow }}); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, db.FileConfig(path), a.ID, a.Label)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return path, d
}

func TestSeedFillsTheDashboard(t *testing.T) {
	ctx := context.Background()
	path, d := seeded(t, false)

	row, err := d.Get(ctx, "SELECT count(*) AS n FROM chats")
	if err != nil {
		t.Fatal(err)
	}
	if n := db.Int(row, "n"); n < 20 {
		t.Fatalf("chats = %d, want at least 20", n)
	}

	img, err := d.Get(ctx, "SELECT object_key FROM media WHERE kind = 'image' AND status = 'stored' LIMIT 1")
	if err != nil {
		t.Fatal(err)
	}
	if img == nil {
		t.Fatal("no stored image")
	}
	store := objects.NewLocal(filepath.Join(filepath.Dir(path), "media-store"))
	res, err := store.Get(ctx, db.Str(img, "object_key"), objects.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Body != nil {
		res.Body.Close()
	}
	if res.Status != 200 {
		t.Fatalf("stored image object: status %d", res.Status)
	}

	items, _, err := queries.ListChats(ctx, d, "vorneo", queries.ListOptions{Tab: "unanswered", Now: fixedNow, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("unanswered tab is empty")
	}
}

func TestSeedWorstAddsTheLongThread(t *testing.T) {
	_, d := seeded(t, true)
	row, err := d.Get(context.Background(), "SELECT count(*) AS n FROM messages")
	if err != nil {
		t.Fatal(err)
	}
	if n := db.Int(row, "n"); n <= 2000 {
		t.Fatalf("messages = %d, want more than 2000", n)
	}
}

package hubdb

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zakiego/wa-hub/internal/accounts"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	n := int64(0)
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "hub.db"), func() int64 { n++; return n })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func ids(t *testing.T, s *Store) []string {
	t.Helper()
	list, err := s.Accounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, a := range list {
		out = append(out, a.ID)
	}
	return out
}

func TestAccountsAddUpdateRemove(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if got := ids(t, s); len(got) != 0 {
		t.Fatalf("fresh hub.db holds %v", got)
	}
	vorneo := accounts.Of("vorneo", func(a *accounts.Account) {
		a.Label, a.Lumbung, a.Database, a.Bucket = "Vorneo", true, "vorneo-wa", "vorneo-wa"
		a.Policy.Send, a.Policy.Skip = true, []string{"video"}
	})
	if err := s.AddAccount(ctx, vorneo); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAccount(ctx, accounts.Of("shop", nil)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAccount(ctx, accounts.Of("vorneo", nil)); !errors.Is(err, ErrExists) {
		t.Fatalf("second vorneo: %v", err)
	}
	got, removed, err := s.Account(ctx, "vorneo")
	if err != nil || removed || got.Label != "Vorneo" || !got.Lumbung || got.Database != "vorneo-wa" || !got.Policy.Send || len(got.Policy.Skip) != 1 {
		t.Fatalf("vorneo = %+v, removed %t, %v", got, removed, err)
	}
	if want := []string{"vorneo", "shop"}; !equal(ids(t, s), want) {
		t.Fatalf("order %v", ids(t, s))
	}

	// An update changes the label and policy, never where the archive is.
	changed := got
	changed.Label, changed.Lumbung, changed.Database = "V", false, "elsewhere"
	changed.Policy.Media = accounts.MediaNone
	if err := s.UpdateAccount(ctx, changed); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.Account(ctx, "vorneo")
	if got.Label != "V" || got.Policy.Media != accounts.MediaNone || !got.Lumbung || got.Database != "vorneo-wa" {
		t.Fatalf("updated %+v", got)
	}

	// Removing keeps the row; adding the id again brings it back where its
	// archive was.
	if err := s.RemoveAccount(ctx, "vorneo"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveAccount(ctx, "vorneo"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove: %v", err)
	}
	if err := s.UpdateAccount(ctx, got); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update a removed one: %v", err)
	}
	if !equal(ids(t, s), []string{"shop"}) {
		t.Fatalf("after remove %v", ids(t, s))
	}
	if _, removed, err := s.Account(ctx, "vorneo"); err != nil || !removed {
		t.Fatalf("removed row: %t %v", removed, err)
	}
	if err := s.AddAccount(ctx, accounts.Of("vorneo", func(a *accounts.Account) { a.Label = "Back" })); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.Account(ctx, "vorneo")
	if got.Label != "Back" || !got.Lumbung || got.Database != "vorneo-wa" {
		t.Fatalf("back as %+v", got)
	}
	if _, _, err := s.Account(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nope: %v", err)
	}
}

func TestImportAccountSkipsWhatIsThere(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	a := accounts.Of("vorneo", func(a *accounts.Account) { a.Lumbung = true })
	if ok, err := s.ImportAccount(ctx, a); err != nil || !ok {
		t.Fatalf("import: %t %v", ok, err)
	}
	if ok, err := s.ImportAccount(ctx, accounts.Of("vorneo", nil)); err != nil || ok {
		t.Fatalf("second import: %t %v", ok, err)
	}
	if err := s.RemoveAccount(ctx, "vorneo"); err != nil {
		t.Fatal(err)
	}
	// A removed row is still there, so an import leaves it removed.
	if ok, err := s.ImportAccount(ctx, a); err != nil || ok {
		t.Fatalf("import over a removed row: %t %v", ok, err)
	}
	if len(ids(t, s)) != 0 {
		t.Fatalf("ids %v", ids(t, s))
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

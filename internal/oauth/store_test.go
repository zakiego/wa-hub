package oauth

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestFullRegistryDropsTheOldestClientsWithoutGrants(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "oauth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := range 3 {
		if err := s.addClient(ctx, Client{ID: fmt.Sprintf("c%d", i), Name: "x", RedirectURIs: []string{"https://a/cb"}, AuthMethod: "none", CreatedAt: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.addGrant(ctx, Grant{ID: "g", ClientID: "c0", Accounts: []string{"a"}, Scopes: []string{"read"}}, "h", code{ClientID: "c0"}); err != nil {
		t.Fatal(err)
	}
	room, err := s.makeRoom(ctx, 3)
	if err != nil || !room {
		t.Fatalf("room %v %v", room, err)
	}
	if _, err := s.client(ctx, "c0"); err != nil {
		t.Fatal("dropped the client with a grant")
	}
	if _, err := s.client(ctx, "c1"); err == nil {
		t.Fatal("kept the oldest client without a grant")
	}
	if _, err := s.client(ctx, "c2"); err != nil {
		t.Fatal("dropped a newer client")
	}
	// Every client holding a grant: no room.
	if err := s.addGrant(ctx, Grant{ID: "g2", ClientID: "c2", Accounts: []string{"a"}, Scopes: []string{"read"}}, "h2", code{ClientID: "c2"}); err != nil {
		t.Fatal(err)
	}
	if room, err := s.makeRoom(ctx, 2); err != nil || room {
		t.Fatalf("room %v %v", room, err)
	}
}

func TestPruneUsesEachCutoff(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "oauth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := int64(10 * 24 * 60 * 60 * 1000)
	if err := s.addPending(ctx, pending{ID: "old", ExpiresAt: now - 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.addPending(ctx, pending{ID: "live", ExpiresAt: now + 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.takePending(ctx, "old"); err == nil {
		t.Fatal("kept an expired consent")
	}
	if _, err := s.takePending(ctx, "live"); err != nil {
		t.Fatal("dropped a live consent")
	}
}

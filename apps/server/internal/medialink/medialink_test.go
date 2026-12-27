package medialink

import (
	"errors"
	"testing"
)

const now = int64(1_790_000_000_000)

func TestLinkOpensOnce(t *testing.T) {
	var s Store
	token, exp, err := s.Mint(Link{Account: "vorneo", Key: "media/vorneo/x"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if exp != now+TTL.Milliseconds() || len(token) != 43 {
		t.Fatalf("exp %d, token of %d", exp, len(token))
	}
	if l, ok := s.Take(token, now+1); !ok || l.Key != "media/vorneo/x" {
		t.Fatalf("%+v %v", l, ok)
	}
	if _, ok := s.Take(token, now+2); ok {
		t.Fatal("a used link opened again")
	}
}

func TestLinkExpiresAndUnknownIsRefused(t *testing.T) {
	var s Store
	token, exp, _ := s.Mint(Link{}, now)
	if _, ok := s.Take(token, exp); ok {
		t.Fatal("an expired link opened")
	}
	for _, bad := range []string{"", "nope", token + "x"} {
		if _, ok := s.Take(bad, now); ok {
			t.Fatalf("%q opened", bad)
		}
	}
}

func TestLinksAreCappedAndExpiredOnesMakeRoom(t *testing.T) {
	var s Store
	for i := 0; i < maxLinks; i++ {
		if _, _, err := s.Mint(Link{}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Mint(Link{}, now); !errors.Is(err, ErrFull) {
		t.Fatalf("err %v", err)
	}
	if _, _, err := s.Mint(Link{}, now+TTL.Milliseconds()); err != nil {
		t.Fatalf("expired links still count: %v", err)
	}
}

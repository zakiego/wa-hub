// Package medialink keeps the download links MCP's get_media_link hands out:
// one attachment each, one download each, gone after TTL.
//
// They live in memory on purpose. A link is worth minutes, so a restart
// losing them costs a second call, and there is no signing secret to deploy
// and nothing to clean up. Only the token's hash is kept, like the API keys
// (internal/tokens).
package medialink

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

// Path is where the links are served. The token goes in the query, which the
// app's request log leaves out.
const Path = "/v1/media-link"

// TTL is how long a link works.
const TTL = 10 * time.Minute

// maxLinks caps the links waiting at once, so a loop can't grow the map forever.
const maxLinks = 1000

// ErrFull is Mint's answer when maxLinks links are waiting.
var ErrFull = errors.New("too many download links are waiting; try again in a few minutes")

// Link is what one token opens.
type Link struct {
	Account, Key, Name, Mime string
	// Expires is when it stops, in Unix ms.
	Expires int64
}

// Store holds the links that haven't been used yet. The zero value is ready.
type Store struct {
	mu    sync.Mutex
	links map[[sha256.Size]byte]Link
}

// Mint keeps l until now+TTL and returns its token and when it expires.
func (s *Store) Mint(l Link, now int64) (string, int64, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", 0, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	l.Expires = now + TTL.Milliseconds()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.links {
		if v.Expires <= now {
			delete(s.links, k)
		}
	}
	if len(s.links) >= maxLinks {
		return "", 0, ErrFull
	}
	if s.links == nil {
		s.links = map[[sha256.Size]byte]Link{}
	}
	s.links[sha256.Sum256([]byte(token))] = l
	return token, l.Expires, nil
}

// Take uses up a token. False for one that is unknown, used or expired, and
// the caller can't tell which.
func (s *Store) Take(token string, now int64) (Link, bool) {
	k := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.links[k]
	delete(s.links, k)
	if !ok || l.Expires <= now {
		return Link{}, false
	}
	return l, true
}

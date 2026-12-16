package accounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// SupervisorID is the ACCOUNT_ID that runs wa-hub-ingest as the supervisor
// of the added accounts (ADR 0010). No account may take it.
const SupervisorID = "added"

// AddedPath is where the accounts made from the dashboard live (ADR 0010):
// WA_HUB_ADDED_ACCOUNTS, else DATA_DIR/accounts.added.json, resolved
// against cwd. DATA_DIR defaults to /data, as everywhere else.
func AddedPath(getenv func(string) string, cwd string) string {
	path := getenv("WA_HUB_ADDED_ACCOUNTS")
	if path == "" {
		dir := getenv("DATA_DIR")
		if dir == "" {
			dir = "/data"
		}
		path = filepath.Join(dir, "accounts.added.json")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	return filepath.Clean(path)
}

// AddedFile is the file the dashboard adds accounts to. It has the same shape
// as accounts.json. A missing file holds no accounts. Every account read from
// it is marked Added, so it keeps its archive under DATA_DIR whatever
// LUMBUNG_URL says: nobody made a Lumbung database or token for it.
type AddedFile struct {
	path string
	// mu makes a read, change and write of the file one step in this process.
	mu sync.Mutex
}

func NewAddedFile(path string) *AddedFile { return &AddedFile{path: path} }

func (f *AddedFile) Path() string { return f.path }

// Load reads the file. A missing or empty file is no accounts.
func (f *AddedFile) Load() ([]Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.load()
}

func (f *AddedFile) load() ([]Account, error) {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("added accounts: %w", err)
	}
	if strings.TrimSpace(string(b)) == "" {
		return nil, nil
	}
	list, err := parseList(b)
	if err != nil {
		return nil, fmt.Errorf("added accounts %s: %w", f.path, err)
	}
	for i := range list {
		list[i].Added = true
	}
	return list, nil
}

// Add appends a to the file. check runs on what the file holds now, under the
// lock, so two adds can't both pass it.
func (f *AddedFile) Add(a Account, check func(existing []Account) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	list, err := f.load()
	if err != nil {
		return err
	}
	if check != nil {
		if err := check(list); err != nil {
			return err
		}
	}
	a.Added = true
	return f.save(append(list, a))
}

// Remove drops the account with id from the file. It reports whether one was
// there.
func (f *AddedFile) Remove(id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	list, err := f.load()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(list, func(a Account) bool { return a.ID == id })
	if i < 0 {
		return false, nil
	}
	return true, f.save(slices.Delete(list, i, i+1))
}

// save writes the file whole: a temp file in the same folder, synced, then
// renamed over the old one, so a reader sees the old file or the new one and
// never half of either.
func (f *AddedFile) save(list []Account) error {
	if list == nil {
		list = []Account{}
	}
	b, err := json.MarshalIndent(struct {
		Accounts []Account `json:"accounts"`
	}{list}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("added accounts: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".accounts.added-*.json")
	if err != nil {
		return fmt.Errorf("added accounts: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("added accounts: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("added accounts: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("added accounts: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return fmt.Errorf("added accounts: %w", err)
	}
	if err := os.Rename(tmp.Name(), f.path); err != nil {
		return fmt.Errorf("added accounts: %w", err)
	}
	return nil
}

// Conflict is why an account can't join a set: its id, database or bucket is
// taken.
func Conflict(a Account, existing []Account) error {
	if a.ID == SupervisorID {
		return fmt.Errorf("accounts: id %s is reserved", a.ID)
	}
	for _, o := range existing {
		switch {
		case o.ID == a.ID:
			return fmt.Errorf("accounts: duplicate id %s", a.ID)
		case o.Database == a.Database:
			return fmt.Errorf("accounts: database %s is used twice", a.Database)
		case o.Bucket == a.Bucket:
			return fmt.Errorf("accounts: bucket %s is used twice", a.Bucket)
		}
	}
	return nil
}

var (
	slugDropRe   = regexp.MustCompile(`[^a-z0-9]+`)
	slugSuffixRe = regexp.MustCompile(`-[0-9]+$`)
)

// Slug turns a label into an account id: lowercase letters, digits and
// single dashes, at most 32 characters. It is "" when the label has none of
// those.
func Slug(label string) string {
	s := strings.ToLower(label)
	s = slugDropRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "-")
	}
	return s
}

// FreeID is base, or base-2, base-3 and so on, whichever taken says is free
// first. The suffix shortens base so the id stays within 32 characters.
func FreeID(base string, taken func(id string) bool) string {
	if !taken(base) {
		return base
	}
	stem := slugSuffixRe.ReplaceAllString(base, "")
	if stem == "" {
		stem = base
	}
	for n := 2; ; n++ {
		suffix := "-" + strconv.Itoa(n)
		s := stem
		if len(s)+len(suffix) > 32 {
			s = strings.TrimRight(s[:32-len(suffix)], "-")
		}
		if id := s + suffix; !taken(id) {
			return id
		}
	}
}

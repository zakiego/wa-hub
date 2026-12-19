package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/hubdb"
)

func init() {
	commands["accounts"] = func(args []string) int {
		cwd, _ := os.Getwd()
		return runAccounts(context.Background(), args, os.Getenv, cwd, os.Stdin, os.Stdout, os.Stderr)
	}
}

const accountsUsage = `usage: wa-hub accounts list [--lumbung]
       wa-hub accounts import [--local] <file|->

list prints one account per line: id, then its Lumbung database when it is kept
in Lumbung. --lumbung lists only those.

import adds the accounts in a file of the old accounts.json shape,
{ "accounts": [...] }, to hub.db, and skips the ids hub.db already has. They are
kept in Lumbung, as accounts.json meant, unless --local or the entry says
"lumbung": false. "-" reads stdin.

Both use DATA_DIR/hub.db (DATA_DIR default /data).`

// dataDir is DATA_DIR, default /data, resolved against cwd.
func dataDir(getenv func(string) string, cwd string) string {
	dir := getenv("DATA_DIR")
	if dir == "" {
		dir = "/data"
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dir)
	}
	return filepath.Clean(dir)
}

// openHub opens DATA_DIR/hub.db, where the accounts live (ADR 0012).
func openHub(ctx context.Context, getenv func(string) string, cwd string) (*hubdb.Store, error) {
	return hubdb.Open(ctx, filepath.Join(dataDir(getenv, cwd), "hub.db"), nowMs)
}

// loadRegistry is the accounts in force in DATA_DIR/hub.db.
func loadRegistry(ctx context.Context, getenv func(string) string, cwd string) (*accounts.Registry, error) {
	hub, err := openHub(ctx, getenv, cwd)
	if err != nil {
		return nil, err
	}
	defer hub.Close()
	return hub.Registry(ctx)
}

// runAccounts is `wa-hub accounts`.
func runAccounts(ctx context.Context, args []string, getenv func(string) string, cwd string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, accountsUsage)
		return 1
	}
	switch args[0] {
	case "list":
		lumbungOnly := false
		for _, a := range args[1:] {
			if a != "--lumbung" {
				fmt.Fprintln(stderr, accountsUsage)
				return 1
			}
			lumbungOnly = true
		}
		reg, err := loadRegistry(ctx, getenv, cwd)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		for _, a := range reg.Accounts() {
			switch {
			case a.Lumbung:
				fmt.Fprintf(stdout, "%s %s\n", a.ID, a.Database)
			case !lumbungOnly:
				fmt.Fprintln(stdout, a.ID)
			}
		}
		return 0
	case "import":
		local := false
		file := ""
		for _, a := range args[1:] {
			switch {
			case a == "--local":
				local = true
			case file == "" && a != "":
				file = a
			default:
				fmt.Fprintln(stderr, accountsUsage)
				return 1
			}
		}
		if file == "" {
			fmt.Fprintln(stderr, accountsUsage)
			return 1
		}
		var b []byte
		var err error
		if file == "-" {
			b, err = io.ReadAll(stdin)
		} else {
			if !filepath.IsAbs(file) {
				file = filepath.Join(cwd, file)
			}
			b, err = os.ReadFile(file)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		list, err := importList(b, local)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		hub, err := openHub(ctx, getenv, cwd)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer hub.Close()
		have, err := hub.Accounts(ctx)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		for _, a := range list {
			if _, _, err := hub.Account(ctx, a.ID); err == nil {
				fmt.Fprintf(stdout, "%s: already in hub.db, skipped\n", a.ID)
				continue
			}
			if err := accounts.Conflict(a, have); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			added, err := hub.ImportAccount(ctx, a)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			if !added {
				fmt.Fprintf(stdout, "%s: already in hub.db, skipped\n", a.ID)
				continue
			}
			have = append(have, a)
			where := "local files"
			if a.Lumbung {
				where = "lumbung " + a.Database
			}
			fmt.Fprintf(stdout, "%s: added (%s)\n", a.ID, where)
		}
		return 0
	}
	fmt.Fprintln(stderr, accountsUsage)
	return 1
}

// importList parses a file of the old accounts.json shape. An entry is kept
// in Lumbung unless local, or the entry itself says "lumbung": false.
func importList(b []byte, local bool) ([]accounts.Account, error) {
	list, err := accounts.ParseList(b)
	if err != nil {
		return nil, err
	}
	raw, err := rawEntries(b)
	if err != nil {
		return nil, err
	}
	if _, err := accounts.NewRegistry(list); err != nil {
		return nil, err
	}
	for i := range list {
		said, ok := raw[i]["lumbung"].(bool)
		list[i].Lumbung = !local
		if ok {
			list[i].Lumbung = said
		}
	}
	return list, nil
}

// rawEntries is each entry of { "accounts": [...] } as JSON left it, to see
// which fields it names. ParseList has checked the shape already.
func rawEntries(b []byte) ([]map[string]any, error) {
	var root struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, fmt.Errorf("accounts: %w", err)
	}
	return root.Accounts, nil
}

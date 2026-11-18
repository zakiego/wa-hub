package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/seed"
)

func init() {
	commands["seed"] = func(args []string) int {
		cwd, _ := os.Getwd()
		return runSeed(context.Background(), args, os.Getenv, cwd, func() int64 { return time.Now().UnixMilli() }, os.Stdout, os.Stderr)
	}
}

const seedUsage = "usage: wa-hub seed [--account id] [--worst] [--force] [path]  (default path data/<account>/inbox.db, deleted first)"

// runSeed is `wa-hub seed`: a demo inbox for the dashboard in development.
// The account comes from accounts.json when it is listed there, else it gets
// every default. It deletes the file it is pointed at, so a path outside the
// working directory needs --force.
func runSeed(ctx context.Context, args []string, getenv func(string) string, cwd string, now func() int64, stdout, stderr io.Writer) int {
	id := "vorneo"
	var worst, force bool
	var path string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--account":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, seedUsage)
				return 1
			}
			id = args[i+1]
			i++
		case a == "--worst":
			worst = true
		case a == "--force":
			force = true
		case strings.HasPrefix(a, "-") || path != "":
			fmt.Fprintln(stderr, seedUsage)
			return 1
		default:
			path = a
		}
	}
	if !accounts.IDRe.MatchString(id) {
		fmt.Fprintf(stderr, "seed: bad account id %q\n", id)
		return 1
	}
	if path == "" {
		path = filepath.Join("data", id, "inbox.db")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	if rel, err := filepath.Rel(cwd, path); !force && (err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		fmt.Fprintf(stderr, "seed: refusing to delete %s, outside the working directory (pass --force)\n", path)
		return 1
	}

	account := accounts.Of(id, func(a *accounts.Account) { a.Label = strings.ToUpper(id[:1]) + id[1:] })
	if reg, err := accounts.Load(getenv, cwd); err == nil {
		if a, ok := reg.Get(id); ok {
			account = a
		}
	}
	counts, err := seed.Run(ctx, seed.Options{Account: account, Path: path, Worst: worst, Now: now})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "seeded %s, media in %s: %d chats, %d messages\n", path, counts.Objects, counts.Chats, counts.Messages)
	return 0
}

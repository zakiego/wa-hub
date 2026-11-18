package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/replay"
)

func init() {
	commands["replay"] = func(args []string) int {
		cwd, _ := os.Getwd()
		return runReplay(context.Background(), args, os.Getenv, cwd, os.Stdout, os.Stderr)
	}
}

const replayUsage = "usage: ACCOUNT_ID=<id> wa-hub replay <source> <target>  (file paths or lumbung:<branch>, two different ones)"

// runReplay is `wa-hub replay <source> <target>`. Each side is a file path,
// or lumbung:<branch> on the account's own database at LUMBUNG_URL. Replay
// into a fresh branch, never into the one the ingest process writes.
func runReplay(ctx context.Context, args []string, getenv func(string) string, cwd string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] == "" || args[1] == "" || args[0] == args[1] {
		fmt.Fprintln(stderr, replayUsage)
		return 1
	}
	from, to := args[0], args[1]
	if to == "lumbung:main" {
		fmt.Fprintln(stderr, "refusing to replay into main, where the ingest process writes: use a fresh branch")
		return 1
	}
	reg, err := accounts.Load(getenv, cwd)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	account, err := reg.Require(getenv("ACCOUNT_ID"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	open := func(spec string) (db.DB, error) {
		cfg, err := replayConfig(spec, getenv, account)
		if err != nil {
			return nil, err
		}
		return db.Open(ctx, cfg, account.ID, account.Label)
	}
	source, err := open(from)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer source.Close()
	target, err := open(to)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer target.Close()
	applied, skipped, err := replay.All(ctx, source, target)
	if err != nil {
		fmt.Fprintf(stderr, "replay stopped after %d events: %v\n", applied, err)
		return 1
	}
	fmt.Fprintf(stdout, "replayed %d events from %s into %s (%d skipped: not written by the Go ingest)\n", applied, source.Label(), target.Label(), skipped)
	return 0
}

func replayConfig(spec string, getenv func(string) string, a accounts.Account) (db.Config, error) {
	branch, ok := strings.CutPrefix(spec, "lumbung:")
	if !ok {
		return db.FileConfig(spec), nil
	}
	if getenv("LUMBUNG_URL") == "" {
		return db.Config{}, fmt.Errorf("%s needs LUMBUNG_URL", spec)
	}
	cfg := db.ConfigFor(getenv, a, branch)
	cfg.Now = func() int64 { return time.Now().UnixMilli() }
	return cfg, nil
}

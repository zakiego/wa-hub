package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/store"
)

func init() {
	commands["renormalize"] = func(args []string) int {
		cwd, _ := os.Getwd()
		return runRenormalize(context.Background(), args, os.Getenv, cwd, os.Stdout, os.Stderr)
	}
}

const renormalizeUsage = "usage: ACCOUNT_ID=<id> wa-hub renormalize <target> [--apply]  (a file path or lumbung:<branch>; without --apply it only reports)"

// runRenormalize is `wa-hub renormalize <target> [--apply]`. It reads every
// unsupported message again from its raw event with the current normalizer
// and fixes the ones it now understands, such as album photos stored before
// the normalizer unwrapped them. Unlike replay it writes in place, so it may
// run on lumbung:main next to the ingest: it only touches unsupported rows and
// adds their media rows, which the ingest's download queue then picks up.
func runRenormalize(ctx context.Context, args []string, getenv func(string) string, cwd string, stdout, stderr io.Writer) int {
	apply := false
	var target string
	for _, a := range args {
		switch {
		case a == "--apply":
			apply = true
		case target == "" && a != "" && !strings.HasPrefix(a, "-"):
			target = a
		default:
			fmt.Fprintln(stderr, renormalizeUsage)
			return 1
		}
	}
	if target == "" {
		fmt.Fprintln(stderr, renormalizeUsage)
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
	cfg, err := replayConfig(target, getenv, account)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	d, err := db.Open(ctx, cfg, account.ID, account.Label)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer d.Close()
	st := store.New(d, account.Policy.Groups, account.Policy.Media).SkipKinds(account.Policy.Skip)
	res, err := st.RenormalizeUnsupported(ctx, apply)
	if err != nil {
		fmt.Fprintf(stderr, "renormalize stopped after %d rows: %v\n", len(res.Changed), err)
		return 1
	}
	byType := map[string]int{}
	media := 0
	for _, c := range res.Changed {
		byType[c.Type]++
		if c.Media {
			media++
		}
	}
	var types []string
	for t, n := range byType {
		types = append(types, fmt.Sprintf("%d %s", n, t))
	}
	sort.Strings(types)
	summary := "none"
	if len(types) > 0 {
		summary = strings.Join(types, ", ")
	}
	verb := "would change"
	if apply {
		verb = "changed"
	}
	fmt.Fprintf(stdout, "%s: %d unsupported rows from the Go ingest checked, %s %d (%s), %d with media",
		d.Label(), res.Checked, verb, len(res.Changed), summary, media)
	if apply {
		fmt.Fprintf(stdout, ", %d queued for download\n", len(res.Queued))
	} else {
		fmt.Fprintln(stdout, ". Dry run: pass --apply to write.")
	}
	return 0
}

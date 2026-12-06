package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/jsstr"
	"github.com/zakiego/wa-hub/internal/tokens"
)

func init() {
	commands["token"] = func(args []string) int {
		return runToken(args, os.Getenv, func() int64 { return time.Now().UnixMilli() }, os.Stdout, os.Stderr)
	}
}

const tokenUsage = "usage: wa-hub token mint --name N --accounts a,b [--triage] [--send] | list | revoke <id>  [--file F]"

// runToken mints, lists and revokes wa-hub tokens (ADR 0004) in the token
// file the app reads. The app re-reads the file on change, so nothing needs a
// restart. mint prints the token once, on stdout and nothing else, so it can
// go straight into a secret.
//
// F defaults to WA_HUB_TOKENS, else ~/.secrets/wa-hub/tokens.json.
func runToken(args []string, getenv func(string) string, now func() int64, stdout, stderr io.Writer) int {
	flag := func(name string) (string, bool) {
		i := slices.Index(args, "--"+name)
		if i < 0 || i+1 >= len(args) {
			return "", false
		}
		return args[i+1], true
	}
	fail := func(msg string) int {
		fmt.Fprintln(stderr, msg)
		return 1
	}
	file, ok := flag("file")
	if !ok {
		file = getenv("WA_HUB_TOKENS")
	}
	if file == "" {
		home, _ := os.UserHomeDir()
		file = filepath.Join(home, ".secrets/wa-hub/tokens.json")
	}
	records := []tokens.Record{}
	if b, err := os.ReadFile(file); err == nil {
		if records, err = tokens.Parse(b); err != nil {
			return fail(err.Error())
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(err.Error())
	}

	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "mint":
		name, ok := flag("name")
		if !ok {
			return fail("--name is required")
		}
		list, ok := flag("accounts")
		if !ok {
			return fail("--accounts is required: a comma list, or * for every account")
		}
		var accts []string
		for _, a := range strings.Split(list, ",") {
			accts = append(accts, strings.TrimSpace(a))
		}
		for _, a := range accts {
			if a != "*" && !accounts.IDRe.MatchString(a) {
				return fail("bad account id " + a)
			}
		}
		if slices.ContainsFunc(records, func(r tokens.Record) bool { return r.Name == name }) {
			return fail("a token named " + name + " exists; revoke it first")
		}
		scopes := []string{tokens.ScopeRead}
		if slices.Contains(args, "--triage") {
			scopes = append(scopes, tokens.ScopeTriage)
		}
		if slices.Contains(args, "--send") {
			scopes = append(scopes, tokens.ScopeSend)
		}
		token, rec := tokens.Mint(name, accts, scopes, now())
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return fail(err.Error())
		}
		if err := tokens.Write(file, append(records, rec)); err != nil {
			return fail(err.Error())
		}
		fmt.Fprintf(stderr, "minted %s (%s): accounts %s; scopes %s; in %s\n", rec.ID, name, strings.Join(accts, ", "), strings.Join(scopes, ", "), file)
		fmt.Fprintln(stdout, token)
	case "list":
		for _, r := range records {
			created := time.UnixMilli(r.CreatedAt).UTC().Format("2006-01-02T15:04:05.000Z")
			fmt.Fprintf(stdout, "%s  %s %s %s %s\n", r.ID, padEnd(r.Name, 24), padEnd(strings.Join(r.Accounts, ","), 20), padEnd(strings.Join(r.Scopes, ","), 12), created)
		}
		if len(records) == 0 {
			fmt.Fprintf(stderr, "no tokens in %s\n", file)
		}
	case "revoke":
		if len(args) < 2 {
			return fail("usage: revoke <id>")
		}
		id := args[1]
		left := slices.DeleteFunc(slices.Clone(records), func(r tokens.Record) bool { return r.ID == id })
		if len(left) == len(records) {
			return fail("no token " + id + " in " + file)
		}
		if err := tokens.Write(file, left); err != nil {
			return fail(err.Error())
		}
		fmt.Fprintf(stderr, "revoked %s\n", id)
	default:
		return fail(tokenUsage)
	}
	return 0
}

// padEnd is JavaScript's String.prototype.padEnd with spaces.
func padEnd(s string, n int) string {
	if l := jsstr.Len(s); l < n {
		return s + strings.Repeat(" ", n-l)
	}
	return s
}

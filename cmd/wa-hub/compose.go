package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/composegen"
)

func init() {
	commands["compose"] = func(args []string) int {
		cwd, _ := os.Getwd()
		return runCompose(args, os.Getenv, cwd, os.Stdout, os.Stderr)
	}
}

const composeUsage = "usage: wa-hub compose [--port N] [--check]  (writes compose.yaml from accounts.json)"

// runCompose writes compose.yaml in cwd from the registry. --check writes
// nothing and exits 1 when the file on disk differs from what it would write.
func runCompose(args []string, getenv func(string) string, cwd string, stdout, stderr io.Writer) int {
	o := composegen.Options{Port: composegen.DefaultPort}
	check := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--check":
			check = true
		case "--port":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, composeUsage)
				return 1
			}
			p, err := strconv.Atoi(args[i+1])
			if err != nil || p < 1 || p > 65535 {
				fmt.Fprintf(stderr, "compose: bad port %q\n", args[i+1])
				return 1
			}
			o.Port = p
			i++
		default:
			fmt.Fprintln(stderr, composeUsage)
			return 1
		}
	}
	reg, err := accounts.Load(getenv, cwd)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	want := composegen.Generate(reg, o)
	path := filepath.Join(cwd, "compose.yaml")
	if check {
		have, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(have, want) {
			fmt.Fprintln(stderr, "compose.yaml is out of date: run wa-hub compose and commit it")
			return 1
		}
		fmt.Fprintln(stdout, "compose.yaml is up to date")
		return 0
	}
	if err := os.WriteFile(path, want, 0o644); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s for %d accounts\n", path, len(reg.IDs()))
	return 0
}

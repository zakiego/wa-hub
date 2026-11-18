// Command wa-hub serves the archive over REST, MCP and the dashboard, and
// carries the maintenance subcommands (token, replay, compose, seed).
package main

import (
	"fmt"
	"os"
	"runtime/debug"
	"sort"

	_ "time/tzdata"
)

// commands maps a subcommand name to its entry point. Later work orders
// register into it from their own files with init.
var commands = map[string]func(args []string) int{
	"version": runVersion,
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		if serve, ok := commands["serve"]; ok {
			return serve(nil)
		}
		usage()
		return 2
	}
	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(os.Stderr, "wa-hub: unknown command %q\n", args[0])
		usage()
		return 2
	}
	return cmd(args[1:])
}

func usage() {
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintln(os.Stderr, "usage: wa-hub <command> [args]")
	fmt.Fprintln(os.Stderr, "commands:")
	for _, n := range names {
		fmt.Fprintf(os.Stderr, "  %s\n", n)
	}
}

func runVersion(_ []string) int {
	version := "(unknown)"
	if info, ok := debug.ReadBuildInfo(); ok {
		version = info.Main.Version
		if version == "" {
			version = "(devel)"
		}
	}
	fmt.Println(version)
	return 0
}

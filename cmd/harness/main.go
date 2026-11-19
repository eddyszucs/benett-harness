// Command harness is the terminal-first AI coding agent harness.
//
// This file is Phase 1 scaffolding: it establishes the module layout, the
// version-injection convention used by the release pipeline, and the command
// line entry point. The interactive TUI and the agent loop are implemented in
// the phases described in docs/ARCHITECTURE.md.
package main

import (
	"flag"
	"fmt"
	"os"
)

// version is injected at build time:
//
//	go build -ldflags "-X main.version=v0.1.0" -o dist/harness ./cmd/harness
//
// and falls back to "dev" for a plain `go build`.
var version = "dev"

func main() {
	fs := flag.NewFlagSet("harness", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "harness %s - a terminal-first AI coding agent harness\n\n", version)
		fmt.Fprintf(fs.Output(), "Usage:\n  harness [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}

	showVersion := fs.Bool("version", false, "print the version and exit")

	if err := fs.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}

	if *showVersion {
		fmt.Printf("harness %s\n", version)
		return
	}

	fmt.Fprintln(os.Stderr,
		"harness: the interactive TUI is not implemented yet.\n"+
			"         See docs/ARCHITECTURE.md, section 'Roadmap', phase 1.")
	os.Exit(1)
}

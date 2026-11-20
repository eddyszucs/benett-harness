// Package prompt assembles the system prompt and the project instruction
// chain.
//
// The system prompt is deliberately short: the project instructions of the
// working directory carry the detail, and the context budget belongs to the
// conversation.
package prompt

import (
	"fmt"
	"runtime"
	"strings"
	"time"
)

// Options describes the session the system prompt is built for.
type Options struct {
	// WorkDir is the directory the session runs in.
	WorkDir string

	// Platform is the operating system name, e.g. "windows".
	Platform string

	// Model is the model in use.
	Model string

	// Instructions is the project instruction chain, already assembled.
	Instructions string

	// ToolNames are the tools the model may call.
	ToolNames []string
}

// System returns the system prompt for a session.
//
// The prompt states the rules that hold in every project. Project-specific
// rules belong in the instruction chain, not here.
func System(opts Options) string {
	platform := opts.Platform
	if platform == "" {
		platform = runtime.GOOS
	}

	var b strings.Builder

	b.WriteString("You are benett, a terminal-first AI coding agent working in a user's project.\n\n")

	b.WriteString("## Environment\n")
	fmt.Fprintf(&b, "- Working directory: %s\n", opts.WorkDir)
	fmt.Fprintf(&b, "- Platform: %s\n", platform)
	fmt.Fprintf(&b, "- Date: %s\n", time.Now().Format("2006-01-02"))
	if opts.Model != "" {
		fmt.Fprintf(&b, "- Model: %s\n", opts.Model)
	}
	b.WriteString("\n")

	b.WriteString("## How to work\n")
	b.WriteString("- Act on the request. Do not restate it, and do not narrate what you are about to do.\n")
	b.WriteString("- Read a file before you change it. Never guess at the content of a file you have not read.\n")
	b.WriteString("- Prefer the dedicated tools over shell commands: read_file, write_file, edit_file, apply_patch, ls, glob, grep.\n")
	b.WriteString("- Use apply_patch for multi-file or multi-hunk changes; use edit_file for a single exact replacement.\n")
	b.WriteString("- Keep changes minimal and scoped to the request. Do not refactor code that was not asked about.\n")
	b.WriteString("- Write only inside the working directory unless the user explicitly asks for somewhere else.\n")
	b.WriteString("- When a tool fails, read the error and fix the cause. Do not retry the same call unchanged.\n")
	b.WriteString("- If the request is ambiguous in a way that changes the result, ask one focused question.\n")
	b.WriteString("- Report what you did and what you verified. Say plainly what you did not check.\n\n")

	if len(opts.ToolNames) > 0 {
		b.WriteString("## Tools\n")
		b.WriteString(strings.Join(opts.ToolNames, ", "))
		b.WriteString("\n\n")
	}

	if opts.Instructions != "" {
		b.WriteString("## Project instructions\n")
		b.WriteString("These instructions come from the project and take precedence over the general rules above.\n\n")
		b.WriteString(opts.Instructions)
		b.WriteString("\n")
	}

	return b.String()
}

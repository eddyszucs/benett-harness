// The data model of a diff review: the scopes, the files, the hunks and the
// lines, with the plain-text rendering of a view. The presentation of the
// viewer lives in diff.go.

package tui

import (
	"fmt"
	"strings"
)

// DiffScope selects what a diff view compares.
type DiffScope string

const (
	// DiffScopeUncommitted is the working tree against HEAD: staged and
	// unstaged tracked changes plus untracked files.
	DiffScopeUncommitted DiffScope = "uncommitted"

	// DiffScopeCommitted is the commits of the branch against the base
	// branch: base..HEAD, no working tree changes and no untracked files.
	DiffScopeCommitted DiffScope = "committed"

	// DiffScopeBase is the working tree against the merge-base of HEAD
	// and the base branch: committed plus uncommitted tracked changes,
	// without untracked files.
	DiffScopeBase DiffScope = "base"

	// DiffScopeAll is DiffScopeBase plus the untracked files: everything
	// against the base branch.
	DiffScopeAll DiffScope = "all"

	// DiffScopeLastTurn is the change the last turn made through benett's
	// own edit tools, read from the session's latest checkpoint. Shell
	// edits are not tracked.
	DiffScopeLastTurn DiffScope = "last-turn"
)

// DiffLine is one line of a hunk. Kind is ' ' (context), '-' (removed),
// '+' (added) or '\\' (the "no newline at end of file" marker, whose Text
// is the marker text without the leading backslash).
type DiffLine struct {
	Kind byte
	Text string
}

// Hunk is one hunk of a file diff.
type Hunk struct {
	Header string
	Lines  []DiffLine
}

// FileDiff is the change of one file.
type FileDiff struct {
	// Path is the path of the file, relative to the working directory
	// with forward slashes when it lies inside it.
	Path string

	// Status is modified, added, deleted or untracked.
	Status string

	// Hunks are the changes of the file, in the order git printed them.
	Hunks []Hunk

	// Binary marks a file git considers binary: there are no hunks.
	Binary bool

	// Truncated marks a file whose lines hit the per-file cap.
	// LinesDropped counts the lines that were left out.
	Truncated bool

	// UntrackedTooLarge marks an untracked file above the size limit:
	// it was not diffed and has no hunks.
	UntrackedTooLarge bool

	// Note is a plain explanation shown instead of (or above) the hunks,
	// such as a snapshot that was skipped because the file was too large.
	Note string

	// LinesDropped is how many lines of the file were left out by a cap.
	LinesDropped int
}

// DiffView is what a diff scope compares.
type DiffView struct {
	// Scope is the scope the view was computed for.
	Scope DiffScope

	// Base is the base ref name when a scope compared against one, such
	// as "origin/main" or "main"; empty otherwise.
	Base string

	// Files are the changed files.
	Files []FileDiff

	// Truncated reports that a view-wide cap (file count or byte budget)
	// was hit: not every file or line is shown.
	Truncated bool

	// NotGit reports that the working directory is not a git repository.
	// It is a fact for the interface to explain, not an error.
	NotGit bool

	// NoCheckpoint reports that the last-turn scope found no edit-tool
	// checkpoint for the session.
	NoCheckpoint bool
}

// RenderText renders the view as a unified-style text diff.
//
// It walks the parsed structures and does not pretend to be the original
// git output: it prints a diff --git header line per file, the hunk
// headers, the lines with their kind prefix, and an explicit marker for
// every cut-off, binary or oversized file. Nothing is left out silently.
func (v *DiffView) RenderText() string {
	var b strings.Builder
	for _, f := range v.Files {
		// The path, note, header and lines come from files a third party
		// may have written: the output goes to a terminal, so control
		// sequences are removed the same way the viewer removes them.
		path := stripControlSequences(f.Path)
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n", path, path)
		if f.Binary {
			fmt.Fprintf(&b, "Binary files differ: %s\n", path)
		}
		if f.UntrackedTooLarge {
			fmt.Fprintf(&b, "... %s: not shown (untracked file larger than 256 KiB)\n", path)
		}
		if f.Note != "" {
			fmt.Fprintf(&b, "... %s: %s\n", path, stripControlSequences(f.Note))
		}
		for _, h := range f.Hunks {
			b.WriteString(stripControlSequences(h.Header))
			b.WriteByte('\n')
			for _, l := range h.Lines {
				b.WriteByte(l.Kind)
				if l.Kind == '\\' {
					b.WriteByte(' ')
				}
				b.WriteString(stripControlSequences(l.Text))
				b.WriteByte('\n')
			}
		}
		if f.Truncated {
			if f.LinesDropped > 0 {
				fmt.Fprintf(&b, "... (truncated: %d more lines not shown)\n", f.LinesDropped)
			} else {
				b.WriteString("... (truncated)\n")
			}
		}
	}
	if v.NoCheckpoint {
		b.WriteString("... no edit-tool changes recorded for the last turn (shell edits are not tracked)\n")
	}
	if len(v.Files) == 0 && !v.NoCheckpoint && !v.NotGit {
		b.WriteString("... no changes in this scope\n")
	}
	if v.Truncated {
		b.WriteString("... (view truncated: not every change is shown)\n")
	}
	return b.String()
}

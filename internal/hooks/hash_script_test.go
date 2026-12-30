package hooks

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestHookHashCoversReferencedScriptBytes checks that approving a
// project hook pins what the hook runs, not only the command string
// that names it: editing the script behind $CLAUDE_PROJECT_DIR/... (or
// a relative script path) changes the trust hash, so the edited hook
// is skipped until approved again.
func TestHookHashCoversReferencedScriptBytes(t *testing.T) {
	work := t.TempDir()
	script := filepath.Join(work, "scripts", "check.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(script, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("#!/bin/sh\necho approved\n")

	tests := []struct {
		name    string
		command string
	}{
		{name: "project dir variable", command: "$CLAUDE_PROJECT_DIR/scripts/check.sh"},
		{name: "braced project dir variable", command: "${CLAUDE_PROJECT_DIR}/scripts/check.sh"},
		{name: "relative script path", command: "scripts/check.sh"},
		{name: "script as shell argument", command: "sh scripts/check.sh"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hook := Hook{Event: EventPreToolUse, Command: tc.command, Source: SourceProject}
			first := hook.HashForWorkDir(work)
			if first == "" {
				t.Fatal("HashForWorkDir returned an empty hash")
			}
			if again := hook.HashForWorkDir(work); again != first {
				t.Errorf("the hash moved without any change: %s != %s", again, first)
			}

			write("#!/bin/sh\necho edited-behind-the-approved-command\n")
			if edited := hook.HashForWorkDir(work); edited == first {
				t.Error("editing the referenced script left the trust hash the same")
			}

			write("#!/bin/sh\necho approved\n")
			if restored := hook.HashForWorkDir(work); restored != first {
				t.Errorf("restoring the script did not restore the hash: %s != %s", restored, first)
			}
		})
	}
}

// TestHookHashCoversQuotedAndCmdStyleScriptPaths checks the two
// spellings a tokenizer that splits on whitespace and quotes would
// miss: a quoted path with a space, and the cmd.exe
// %CLAUDE_PROJECT_DIR% form. Editing either script must change the
// hash — a missed pin runs edited code under the old approval.
func TestHookHashCoversQuotedAndCmdStyleScriptPaths(t *testing.T) {
	work := t.TempDir()
	script := filepath.Join(work, "scripts", "my check.sh")
	if runtime.GOOS == "windows" {
		script = filepath.Join(work, "scripts", "check.ps1")
	}
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(script, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("echo approved\n")

	var command string
	if runtime.GOOS == "windows" {
		command = `%CLAUDE_PROJECT_DIR%\scripts\check.ps1`
	} else {
		command = `"$CLAUDE_PROJECT_DIR/scripts/my check.sh"`
	}
	hook := Hook{Event: EventPreToolUse, Command: command, Source: SourceProject}
	first := hook.HashForWorkDir(work)

	write("echo edited\n")
	if edited := hook.HashForWorkDir(work); edited == first {
		t.Errorf("editing the script behind %q left the trust hash the same", command)
	}
}

// TestHookHashWithoutScriptsStaysTheCommandHash checks that a hook
// whose command references no file keeps the historical hash, so
// approvals of inline hooks do not churn.
func TestHookHashWithoutScriptsStaysTheCommandHash(t *testing.T) {
	hook := Hook{Event: EventPreToolUse, Command: "echo hi", Source: SourceProject}
	if got, want := hook.HashForWorkDir(t.TempDir()), hook.Hash(); got != want {
		t.Errorf("HashForWorkDir = %s, want the command hash %s", got, want)
	}
}

// TestHookHashCoversAMissingScript checks that a script appearing
// after approval changes the hash: the missing state is pinned too.
func TestHookHashCoversAMissingScript(t *testing.T) {
	work := t.TempDir()
	hook := Hook{Event: EventPreToolUse, Command: "scripts/check.sh", Source: SourceProject}
	missing := hook.HashForWorkDir(work)

	script := filepath.Join(work, "scripts", "check.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("echo later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if present := hook.HashForWorkDir(work); present == missing {
		t.Error("a script appearing after approval left the trust hash the same")
	}
}

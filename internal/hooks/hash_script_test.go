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

	// A cd through a substitution the evaluator cannot resolve makes
	// the hook unpinnable: its hash must never stabilize into an
	// approval (fail closed), unlike a resolvable echo substitution.
	projectVarTest := Hook{Event: EventPreToolUse, Command: `cd "$(eval echo scripts)"; ./run.sh`, Source: SourceProject}
	if a, b := projectVarTest.HashForWorkDir(work), projectVarTest.HashForWorkDir(work); a == b {
		t.Error("an unresolvable cd substitution produced a stable, approvable hash")
	}
	if runtime.GOOS != "windows" {
		specialTest := Hook{Event: EventPreToolUse, Command: `false; cd "$?"scripts; ./run.sh`, Source: SourceProject}
		if a, b := specialTest.HashForWorkDir(work), specialTest.HashForWorkDir(work); a == b {
			t.Error("a special-parameter cd produced a stable, approvable hash")
		}
		compoundTest := Hook{Event: EventPreToolUse, Command: `cd "${NO_SUCH_VAR:-scripts}"; ./run.sh`, Source: SourceProject}
		if a, b := compoundTest.HashForWorkDir(work), compoundTest.HashForWorkDir(work); a == b {
			t.Error("a compound-expansion cd produced a stable, approvable hash")
		}
	}

	// The project-dir spelling follows the platform shell: $VAR on
	// POSIX, %VAR% under cmd.exe.
	projectVar := "$CLAUDE_PROJECT_DIR/scripts/check.sh"
	bracedVar := "${CLAUDE_PROJECT_DIR}/scripts/check.sh"
	if runtime.GOOS == "windows" {
		projectVar = `%CLAUDE_PROJECT_DIR%\scripts\check.sh`
		bracedVar = projectVar
	}
	tests := []struct {
		name    string
		command string
	}{
		{name: "project dir variable", command: projectVar},
		{name: "braced project dir variable", command: bracedVar},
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

// TestHookHashCoversCommonShellForms checks the script spellings a
// naive token scan misses: a cd into the directory, an interpreter
// argument without extension, a sh -c payload, a glob, and a $HOME
// path. Editing the real script must change the hash in every form.
func TestHookHashCoversCommonShellForms(t *testing.T) {
	work := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)

	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(work, "scripts", "check.sh")
	write(script, "echo approved\n")
	write(filepath.Join(work, "script"), "echo approved\n")
	write(filepath.Join(work, "runner"), "echo approved\n")
	write(filepath.Join(home, "check.sh"), "echo approved\n")

	tests := []struct {
		name    string
		command string
		edit    func()
	}{
		{
			name:    "cd into the scripts directory",
			command: "cd scripts && ./check.sh",
			edit:    func() { write(script, "echo edited\n") },
		},
		{
			name:    "interpreter argument without extension",
			command: "bash script",
			edit:    func() { write(filepath.Join(work, "script"), "echo edited\n") },
		},
		{
			name:    "source argument without extension",
			command: "source runner",
			edit:    func() { write(filepath.Join(work, "runner"), "echo edited\n") },
		},
		{
			name:    "sh -c payload",
			command: "sh -c 'scripts/check.sh --flag'",
			edit:    func() { write(script, "echo edited\n") },
		},
		{
			name:    "globbed scripts",
			command: "scripts/*.sh",
			edit:    func() { write(script, "echo edited\n") },
		},
		{
			name:    "home variable path",
			command: "$HOME/check.sh",
			edit:    func() { write(filepath.Join(home, "check.sh"), "echo edited\n") },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "home variable path" && runtime.GOOS == "windows" {
				t.Skip("POSIX $HOME spelling")
			}
			// Reset every fixture: an earlier subtest edited some of
			// them, and the hash must be taken from the approved bytes.
			write(script, "echo approved\n")
			write(filepath.Join(work, "script"), "echo approved\n")
			write(filepath.Join(work, "runner"), "echo approved\n")
			write(filepath.Join(home, "check.sh"), "echo approved\n")
			hook := Hook{Event: EventPreToolUse, Command: tc.command, Source: SourceProject}
			first := hook.HashForWorkDir(work)
			tc.edit()
			if edited := hook.HashForWorkDir(work); edited == first {
				t.Errorf("editing the script behind %q left the trust hash the same", tc.command)
			}
		})
	}
}

// TestHookHashCoversShellSpellingsRoundTwo checks the forms a
// tokenizer can still miss: a cmd.exe apostrophe before a real
// command, CD spellings, interpreter option lists before -c, chained
// interpreters, tracked assignments, and cmd/PowerShell payloads.
func TestHookHashCoversShellSpellingsRoundTwo(t *testing.T) {
	tests := []struct {
		name     string
		platform string // "", "windows" or "posix"
		rel      string
		command  string
	}{
		{name: "cmd apostrophe does not swallow the next command", platform: "windows", rel: `scripts\run.bat`, command: `echo don't && scripts\run.bat`},
		{name: "cmd CD uppercase", platform: "windows", rel: `scripts\run.bat`, command: `CD scripts && run.bat`},
		{name: "cmd cd slash-d", platform: "windows", rel: `scripts\run.bat`, command: `cd /d scripts && run.bat`},
		{name: "sh flags before -c", platform: "posix", rel: "scripts/check.sh", command: "sh -e -c 'scripts/check.sh --flag'"},
		{name: "bash combined -lc payload", platform: "posix", rel: "scripts/check.sh", command: "bash -lc 'scripts/check.sh --flag'"},
		{name: "bash -x extensionless script", platform: "posix", rel: "script", command: "bash -x script"},
		{name: "env-assignment chained interpreter", platform: "posix", rel: "script", command: "env FOO=1 bash script"},
		{name: "tracked assignment in cd", platform: "posix", rel: "scripts/check.sh", command: `DIR=scripts && cd "$DIR" && ./check.sh`},
		{name: "cmd /c payload", platform: "windows", rel: `scripts\run.bat`, command: `cmd /c "cd scripts && run.bat"`},
		{name: "powershell -Command payload", platform: "windows", rel: `scripts\run.ps1`, command: `powershell -Command "cd scripts; ./run.ps1"`},
		{name: "bash -o takes a value before -c", platform: "posix", rel: "scripts/check.sh", command: "bash -o pipefail -c 'scripts/check.sh --flag'"},
		{name: "cmd slash-value flag before /c", platform: "windows", rel: `scripts\run.bat`, command: `cmd /v:on /c "cd scripts && run.bat"`},
		{name: "powershell noninteractive before -Command", platform: "windows", rel: `scripts\run.ps1`, command: `powershell -NonInteractive -Command "cd scripts; ./run.ps1"`},
		{name: "cd with no operand keeps the base", platform: "windows", rel: `scripts\run.bat`, command: `cd & scripts\run.bat`},
		{name: "cd with no operand before separator", platform: "posix", rel: "scripts/check.sh", command: "cd; scripts/check.sh"},
		{name: "substitution inside double quotes", platform: "posix", rel: "scripts/run.sh", command: `echo "$(sh scripts/run.sh)"`},
		{name: "mixed quote concatenation expands", platform: "posix", rel: "scripts/run.sh", command: `DIR=scripts; ''"$DIR"/run.sh`},
		{name: "PWD variable path", platform: "posix", rel: "scripts/run.sh", command: `"$PWD/scripts/run.sh"`},
		{name: "cd dash returns to previous directory", platform: "posix", rel: "scripts/run.sh", command: "cd scripts; cd ..; cd -; ./run.sh"},
		{name: "bare -c does not consume the next command", platform: "posix", rel: "scripts/run.sh", command: "bash -c; cd scripts; ./run.sh"},
		{name: "bash -O option value before -c", platform: "posix", rel: "scripts/check.sh", command: "bash -O extglob -c 'scripts/check.sh --flag'"},
		{name: "node extensionless script", platform: "posix", rel: "runner", command: "node runner"},
		{name: "powershell -c alias payload", platform: "windows", rel: `scripts\run.ps1`, command: `powershell -c "cd scripts; ./run.ps1"`},
		{name: "subshell cd does not leak", platform: "posix", rel: "run.sh", command: "(cd scripts); ./run.sh"},
		{name: "pipeline cd does not leak", platform: "posix", rel: "run.sh", command: "cd scripts | cat; ./run.sh"},
		{name: "background cd does not leak", platform: "posix", rel: "run.sh", command: "cd scripts & ./run.sh"},
		{name: "unquoted substitution cd does not leak", platform: "posix", rel: "run.sh", command: "echo $(cd scripts); ./run.sh"},
		{name: "unset variable in cd expands empty", platform: "posix", rel: "scripts/run.sh", command: `cd "$NO_SUCH_VAR"scripts; ./run.sh`},
		{name: "escaped dollar is a literal directory", platform: "posix", rel: "$DIR/run.sh", command: `\$DIR/run.sh`},
		{name: "escaped dollar in double quotes is literal", platform: "posix", rel: "$DIR/run.sh", command: `"\$DIR/run.sh"`},
		{name: "grouping subshell cd does not leak", platform: "posix", rel: "run.sh", command: "(cd scripts); ./run.sh"},
		{name: "unquoted substitution cd does not leak", platform: "posix", rel: "run.sh", command: "echo $( cd scripts); ./run.sh"},
		{name: "IFS field splitting reaches the script", platform: "posix", rel: "scripts/run.sh", command: "sh${IFS}scripts/run.sh"},
		{name: "cd through echo substitution", platform: "posix", rel: "scripts/run.sh", command: `cd "$(echo scripts)"; ./run.sh`},
		{name: "commented cd does not move the base", platform: "posix", rel: "run.sh", command: "# cd scripts\n./run.sh"},
		{name: "pipeline right side starts at the base", platform: "posix", rel: "run.sh", command: "cd scripts | ./run.sh"},
		{name: "mixed-quote IFS splitting", platform: "posix", rel: "scripts/run.sh", command: "''sh${IFS}scripts/run.sh"},
		{name: "custom IFS splitting", platform: "posix", rel: "scripts/run.sh", command: "IFS=:; X=sh:scripts/run.sh; $X"},
		{name: "printf newline substitution in cd", platform: "posix", rel: "scripts/run.sh", command: `cd "$(printf 'scripts\n')"; ./run.sh`},
		{name: "cd operand splits into too many fields", platform: "posix", rel: "run.sh", command: "DIR='scripts extra'; cd $DIR; ./run.sh"},
		{name: "literal colon is not an IFS split", platform: "posix", rel: "run.sh", command: "IFS=:; cd:scripts${NO_SUCH_VAR}\n./run.sh"},
		{name: "quoted IFS does not split a command word", platform: "posix", rel: "run.sh", command: "\"cd${IFS}scripts\"\n./run.sh"},
		{name: "evaluated substitution in script path is pinned", platform: "posix", rel: "scripts/run.sh", command: "./$(echo scripts)/run.sh"},
		{name: "explicitly empty IFS disables splitting", platform: "posix", rel: "scripts extra/run.sh", command: "IFS=; X='scripts extra'; cd $X; ./run.sh"},
		{name: "printf octal escape in cd substitution", platform: "posix", rel: "scripts/run.sh", command: `cd "$(printf 'script\163')"; ./run.sh`},
		{name: "empty quoted prefix before leading IFS expansion", platform: "posix", rel: "scripts/run.sh", command: "X=' scripts'; cd ''$X; ./run.sh"},
		{name: "empty quoted cd operand stays", platform: "posix", rel: "run.sh", command: `cd ""; ./run.sh`},
		{name: "failed empty cd leaves OLDPWD intact", platform: "posix", rel: "run.sh", command: `cd scripts; cd ""; cd -; ./run.sh`},
		{name: "printf octal escape at format start", platform: "posix", rel: "scripts/run.sh", command: `cd "$(printf '\163cripts')"; ./run.sh`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.platform == "windows" && runtime.GOOS != "windows" {
				t.Skip("Windows shell forms")
			}
			if tc.platform == "posix" && runtime.GOOS == "windows" {
				t.Skip("POSIX shell forms")
			}
			work := t.TempDir()
			script := filepath.Join(work, tc.rel)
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
			hook := Hook{Event: EventPreToolUse, Command: tc.command, Source: SourceProject}
			first := hook.HashForWorkDir(work)
			write("echo edited\n")
			if edited := hook.HashForWorkDir(work); edited == first {
				t.Errorf("editing the script behind %q left the trust hash the same", tc.command)
			}
		})
	}
}

// TestHookHashMatchesAcrossCheckouts checks that identical script
// bytes under two checkout roots (a session checkout and a worktree)
// pin the same hash, so a worktree child can match an approval given
// for the project, while different bytes still differ.
func TestHookHashMatchesAcrossCheckouts(t *testing.T) {
	main := t.TempDir()
	worktree := t.TempDir()
	for _, root := range []string{main, worktree} {
		script := filepath.Join(root, "scripts", "check.sh")
		if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(script, []byte("echo same\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	projectVar := "$CLAUDE_PROJECT_DIR/scripts/check.sh"
	if runtime.GOOS == "windows" {
		projectVar = `%CLAUDE_PROJECT_DIR%\scripts\check.sh`
	}
	hook := Hook{Event: EventPreToolUse, Command: projectVar, Source: SourceProject}
	if hook.HashForWorkDir(main) != hook.HashForWorkDir(worktree) {
		t.Error("identical scripts in two checkouts pinned different hashes")
	}
	edited := filepath.Join(worktree, "scripts", "check.sh")
	if err := os.WriteFile(edited, []byte("echo different\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if hook.HashForWorkDir(main) == hook.HashForWorkDir(worktree) {
		t.Error("different scripts in two checkouts pinned the same hash")
	}
}

// TestEvalEchoPrintfOctalEscapes checks the printf evaluator
// directly: octal escapes in the middle of the format keep the
// following character, and unknown escapes fail closed.
func TestEvalEchoPrintfOctalEscapes(t *testing.T) {
	tests := []struct {
		name  string
		inner string
		want  string
		ok    bool
	}{
		{name: "octal at start keeps following text", inner: `printf '\163cripts'`, want: "scripts", ok: true},
		{name: "octal at end", inner: `printf 'script\163'`, want: "scripts", ok: true},
		{name: "leading zero octal", inner: `printf '\0163cripts'`, want: "scripts", ok: true},
		{name: "simple escapes", inner: `printf 'a\tb\nc'`, want: "a\tb\nc", ok: true},
		{name: "unknown escape fails closed", inner: `printf 'a\qb'`, ok: false},
		{name: "backslash-c stops output", inner: `printf 'ab\cd'`, want: "ab", ok: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := evalEchoCommand(tc.inner, t.TempDir(), map[string]string{}, shellPosix)
			if ok != tc.ok {
				t.Fatalf("evalEchoCommand(%q) ok = %v, want %v (value %q)", tc.inner, ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Errorf("evalEchoCommand(%q) = %q, want %q", tc.inner, got, tc.want)
			}
		})
	}
}

// TestHookHashPowerShellPayloadKeepsSpacedPathsWhole checks that a
// PowerShell payload does not get POSIX field splitting: a project
// path containing a space stays one cd operand. Windows only (the
// hook shell there is cmd.exe and the payload shell is PowerShell).
func TestHookHashPowerShellPayloadKeepsSpacedPathsWhole(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell payload forms")
	}
	base := t.TempDir()
	work := filepath.Join(base, "first last", "repo")
	script := filepath.Join(work, "scripts", "run.ps1")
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
	hook := Hook{Event: EventPreToolUse, Command: `powershell -Command "cd $env:CLAUDE_PROJECT_DIR\scripts; ./run.ps1"`, Source: SourceProject}
	first := hook.HashForWorkDir(work)
	write("echo edited\n")
	if edited := hook.HashForWorkDir(work); edited == first {
		t.Error("editing the script behind a spaced PowerShell cd left the trust hash the same")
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

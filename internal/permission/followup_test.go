package permission

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// nestedEscapedBacktick builds "echo `echo \`<inner>\“" with the inner
// backticks escaped, as a POSIX shell nests them.
func nestedEscapedBacktick(inner string) string {
	return "echo " + "`" + "echo " + `\` + "`" + inner + `\` + "`" + "`"
}

func TestFollowupF1EscapedBackticks(t *testing.T) {
	t.Run("rm under echo:* must not be allowed", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
		cmd := nestedEscapedBacktick("rm -rf /")
		got, reason := decideWithReason(t, p, nil, shellCall(cmd))
		if got == Allow {
			t.Fatalf("Decide(%q) = Allow: an escaped nested backtick was allowed under echo:*", cmd)
		}
		if got != Prompt {
			t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
		}
	})

	t.Run("git write prompts the git guard", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
		})
		cmd := nestedEscapedBacktick("git push")
		got, reason := decideWithReason(t, p, nil, shellCall(cmd))
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
		}
	})
}

func TestFollowupF2Comments(t *testing.T) {
	multiline := "echo ok # \"\nrm -rf /\n# \""

	t.Run("comment-quote multiline splits the executed line", func(t *testing.T) {
		// POSIX comments skip the quote to the newline. The cmd.exe model
		// has no comments: the line ends at the newline (even inside the
		// quote) and the quote characters remain ordinary bytes.
		posix := scanShell(multiline, false)
		wantPOSIX := []string{"echo ok", "rm -rf /"}
		if !reflect.DeepEqual(posix.Top, wantPOSIX) {
			t.Errorf("POSIX Top = %#v, want %#v", posix.Top, wantPOSIX)
		}
		if posix.Unclassified {
			t.Error("POSIX Unclassified = true, want false")
		}
		cmd := scanShell(multiline, true)
		wantCmd := []string{`echo ok # "`, "rm -rf /", `# "`}
		if !reflect.DeepEqual(cmd.Top, wantCmd) {
			t.Errorf("cmd Top = %#v, want %#v", cmd.Top, wantCmd)
		}
		if !cmd.Unclassified {
			t.Error("cmd Unclassified = false, want true: the trailing quote is still open")
		}
	})

	t.Run("allowlist sees the command after the comment quote", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
		got, _ := decideWithReason(t, p, nil, shellCall(multiline))
		if got != Prompt {
			t.Errorf("Decide = %v, want Prompt: echo:* must not approve the rm line", got)
		}
	})

	t.Run("deny sees the command after the comment quote", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "rm:*"}}}},
		})
		got, reason := decideWithReason(t, p, nil, shellCall(multiline))
		if got != Deny || reason != "allowlist deny" {
			t.Errorf("Decide = %v (%q), want Deny allowlist deny", got, reason)
		}
	})

	t.Run("comment inside substitution with a quote keeps the close", func(t *testing.T) {
		cmd := "echo $(echo hi # \" )\necho ok)"
		scan := scanShell(cmd, false)
		wantTop := []string{`echo $(echo hi # " )` + "\necho ok)"}
		if !reflect.DeepEqual(scan.Top, wantTop) {
			t.Errorf("Top = %#v, want %#v", scan.Top, wantTop)
		}
		if !scan.HasSubstitution || scan.Unclassified {
			t.Errorf("HasSubstitution=%v Unclassified=%v, want true false", scan.HasSubstitution, scan.Unclassified)
		}
		wantSegs := []string{`echo $(echo hi # " )` + "\necho ok)", "echo hi", "echo ok"}
		if got := segmentTexts(scan); !reflect.DeepEqual(got, wantSegs) {
			t.Errorf("Segments = %#v, want %#v", got, wantSegs)
		}
	})

	t.Run("hash mid-word is literal", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			scan := scanShell("echo a#b", cmdStyle)
			if scan.Unclassified {
				t.Errorf("cmdStyle=%v Unclassified = true, want false", cmdStyle)
			}
			if len(scan.Segments) != 1 {
				t.Fatalf("cmdStyle=%v segments = %#v, want one", cmdStyle, segmentTexts(scan))
			}
			wantWords := []string{"echo", "a#b"}
			if !reflect.DeepEqual(scan.Segments[0].Words, wantWords) {
				t.Errorf("cmdStyle=%v Words = %#v, want %#v", cmdStyle, scan.Segments[0].Words, wantWords)
			}
		}
	})

	t.Run("case pattern closes early but the git write is still found", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
		cmd := "echo $(case x in a) git push;; esac)"
		got, reason := decideWithReason(t, p, nil, shellCall(cmd))
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
		}
	})
}

func TestFollowupF3ParameterExpansion(t *testing.T) {
	t.Run("IFS split git write in a substitution", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
		})
		for _, cmd := range []string{
			"echo $(git${IFS}push)",
			"git${IFS}push",
		} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		}
		// After the IFS low fix $IFS followed by a name character is not
		// rewritten. In the cmd.exe model the single quote survives in the
		// word, so the guard still fires; on POSIX the quote boundary is
		// gone from the dequoted word and the command-word opacity gate
		// prompts instead. Either way it never allows.
		got, reason := decideWithReason(t, p, nil, shellCall("git$IFS'push'"))
		if got != Prompt {
			t.Errorf("Decide(git$IFS'push') = %v (%q), want Prompt", got, reason)
		}
		if reason != "git guard" && reason != ReasonShellSubstitution {
			t.Errorf("reason = %q, want git guard or substitution guard", reason)
		}
	})

	t.Run("variable command word prompts", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, shellCall("g=git; $g push"))
		if got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt", got, reason)
		}
		if reason != ReasonShellSubstitution && reason != "git guard" {
			t.Errorf("reason = %q, want the substitution guard or git guard", reason)
		}
	})

	t.Run("argument dollar and assignment dollar stay classified", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			if scan := scanShell("echo $HOME", cmdStyle); scan.Unclassified {
				t.Errorf("cmdStyle=%v echo $HOME Unclassified = true, want false", cmdStyle)
			}
			if scan := scanShell("x=$y echo hi", cmdStyle); scan.Unclassified {
				t.Errorf("cmdStyle=%v x=$y echo hi Unclassified = true, want false", cmdStyle)
			}
		}
	})
}

func TestFollowupF4CommandWordTracking(t *testing.T) {
	work := t.TempDir()
	// The guard prompts in the asking modes; bypass mode auto-approves an
	// unclassified command, so the fail-closed assertion runs in default mode.
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

	for _, cmd := range []string{
		`X="a b" $(echo g)it push`,
		`X=$(echo a b) $(echo g)it push`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got == Allow {
				t.Fatalf("Decide(%q) = Allow in default mode: misplaced command-word substitution", cmd)
			}
			if got != Prompt {
				t.Errorf("Decide = %v (%q), want Prompt", got, reason)
			}
		})
	}

	t.Run("echo $(date) stays classified", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			scan := scanShell("echo $(date)", cmdStyle)
			if scan.Unclassified {
				t.Errorf("cmdStyle=%v Unclassified = true, want false", cmdStyle)
			}
			want := []string{"echo $(date)", "date"}
			if got := segmentTexts(scan); !reflect.DeepEqual(got, want) {
				t.Errorf("cmdStyle=%v Segments = %#v, want %#v", cmdStyle, got, want)
			}
		}
	})

	t.Run("x=$(git push) stays classified and prompts the guard", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			if scan := scanShell("x=$(git push)", cmdStyle); scan.Unclassified {
				t.Errorf("cmdStyle=%v Unclassified = true, want false", cmdStyle)
			}
		}
		allowGit := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}
		bp := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{allowGit}})
		got, reason := decideWithReason(t, bp, nil, shellCall("x=$(git push)"))
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
		}
	})
}

func TestFollowupF5GitTokenization(t *testing.T) {
	t.Run("word splitting honors quoting and escapes", func(t *testing.T) {
		winGit := "C:" + "\\tools\\git.exe"
		tests := []struct {
			name     string
			command  string
			cmdStyle bool
			want     []string
		}{
			{name: "double quote concatenation POSIX", command: `git p"ush"`, want: []string{"git", "push"}},
			{name: "double quote concatenation cmd", command: `git p"ush"`, cmdStyle: true, want: []string{"git", "push"}},
			{name: "single quote concatenation POSIX", command: `git 'pu'sh`, want: []string{"git", "push"}},
			{name: "mixed quotes POSIX", command: `git 'pu'"sh"`, want: []string{"git", "push"}},
			{name: "backslash escape POSIX", command: `git pus\h`, want: []string{"git", "push"}},
			{name: "backslash literal cmd", command: `git pus\h`, cmdStyle: true, want: []string{"git", `pus\h`}},
			{name: "windows path intact cmd", command: "git " + winGit + " push", cmdStyle: true, want: []string{"git", winGit, "push"}},
			{name: "quoted option value both modes POSIX", command: `git -C "My Repo" push`, want: []string{"git", "-C", "My Repo", "push"}},
			{name: "quoted option value both modes cmd", command: `git -C "My Repo" push`, cmdStyle: true, want: []string{"git", "-C", "My Repo", "push"}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				scan := scanShell(tt.command, tt.cmdStyle)
				if len(scan.Segments) != 1 {
					t.Fatalf("segments = %#v, want one", segmentTexts(scan))
				}
				if !reflect.DeepEqual(scan.Segments[0].Words, tt.want) {
					t.Errorf("Words = %#v, want %#v", scan.Segments[0].Words, tt.want)
				}
			})
		}
	})

	t.Run("POSIX backslash escape triggers the guard", func(t *testing.T) {
		scan := scanShell(`git pus\h`, false)
		if len(scan.Segments) != 1 || !segmentIsGitWrite(scan.Segments[0].Words) {
			t.Errorf("git pus\\h words = %#v, want a git write", scan.Segments)
		}
	})

	t.Run("git write rows prompt the guard", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
		})
		for _, cmd := range []string{
			`git p"ush"`,
			`git 'pu'sh'`,
			`git 'push'`,
			`git -C "My Repo" push`,
			`git 2>/dev/null push`,
			`git 2>&1 push`,
			`git >/dev/null push`,
			`git > out push`,
		} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		}
		// R4-9: the cmd.exe model treats '&' as a separator for bare &>,
		// so the POSIX ampersand redirection is asserted through the POSIX
		// scanner and guard; the policy assertion runs on POSIX-model hosts.
		for _, cmd := range []string{`git &>/dev/null push`} {
			if !posixSegmentIsGitWrite(cmd) {
				t.Errorf("POSIX guard missed %q", cmd)
			}
			if !platformCmdStyle() {
				got, reason := decideWithReason(t, p, nil, shellCall(cmd))
				if got != Prompt || reason != "git guard" {
					t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
				}
			}
		}
	})

	t.Run("redirection operators stay in one segment in POSIX mode", func(t *testing.T) {
		for _, cmd := range []string{"echo 2>&1", "git 2>&1 push", "git &>/dev/null push"} {
			scan := scanShell(cmd, false)
			if len(scan.Top) != 1 || scan.Top[0] != cmd {
				t.Errorf("POSIX Top(%q) = %#v, want one segment", cmd, scan.Top)
			}
		}
		// R5-1: cmd.exe keeps handle duplication (2>&1, >&2) attached but
		// bare &>/| still separate in the cmd.exe model.
		cmdCases := map[string][]string{
			"echo 2>&1":            {"echo 2>&1"},
			"git 2>&1 push":        {"git 2>&1 push"},
			"git &>/dev/null push": {"git", ">/dev/null push"},
		}
		for cmd, want := range cmdCases {
			if got := scanShell(cmd, true).Top; !reflect.DeepEqual(got, want) {
				t.Errorf("cmd Top(%q) = %#v, want %#v", cmd, got, want)
			}
		}
	})
}

func TestFollowupF6CmdCaretAndPercent(t *testing.T) {
	t.Run("caret escapes the quote in cmdStyle only", func(t *testing.T) {
		cmd := `echo ^" & calc "`
		posix := scanShell(cmd, false)
		if !reflect.DeepEqual(posix.Top, []string{cmd}) {
			t.Errorf("POSIX Top = %#v, want one segment %q", posix.Top, cmd)
		}
		cmdScan := scanShell(cmd, true)
		want := []string{`echo ^"`, `calc "`}
		if !reflect.DeepEqual(cmdScan.Top, want) {
			t.Errorf("cmd Top = %#v, want %#v", cmdScan.Top, want)
		}
	})

	t.Run("caret inside a cmd word is literal for the token", func(t *testing.T) {
		scan := scanShell("git p^ush", true)
		if len(scan.Segments) != 1 {
			t.Fatalf("segments = %#v, want one", segmentTexts(scan))
		}
		want := []string{"git", "push"}
		if !reflect.DeepEqual(scan.Segments[0].Words, want) {
			t.Errorf("Words = %#v, want %#v", scan.Segments[0].Words, want)
		}
		if !segmentIsGitWrite(scan.Segments[0].Words) {
			t.Error("git p^ush words are not a git write")
		}
	})

	t.Run("percent expansion in command word is unclassified", func(t *testing.T) {
		if scan := scanShell("%g% push", true); !scan.Unclassified {
			t.Error("cmdStyle percent command word Unclassified = false, want true")
		}
		if scan := scanShell("%g% push", false); scan.Unclassified {
			t.Error("POSIX percent command word Unclassified = true, want false")
		}
		if scan := scanShell("echo %VAR%", true); scan.Unclassified {
			t.Error("cmdStyle argument percent expansion Unclassified = true, want false")
		}
	})
}

func TestFollowupF7ArithmeticSubstitution(t *testing.T) {
	cmd := "echo $((1+$(git push)))"
	scan := scanShell(cmd, false)
	if !scan.HasSubstitution || !scan.Unclassified {
		t.Errorf("HasSubstitution=%v Unclassified=%v, want true true", scan.HasSubstitution, scan.Unclassified)
	}
	want := []string{cmd, "git push"}
	if got := segmentTexts(scan); !reflect.DeepEqual(got, want) {
		t.Errorf("Segments = %#v, want %#v", got, want)
	}

	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
	})
	got, reason := decideWithReason(t, p, nil, shellCall(cmd))
	if got != Prompt || reason != "git guard" {
		t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
	}
}

func TestFollowupF8RememberUnclassifiedDegrades(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})

	call := shellCall("cat <<EOF")
	if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
		t.Fatalf("Remember always: %v", err)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("allowlist file written for an unclassified command: %v", err)
	}
	list, err := LoadAllowlist(local)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	if len(list.Allow) != 0 {
		t.Errorf("allowlist allow = %+v, want none", list.Allow)
	}
	got, reason := decideWithReason(t, p, nil, call)
	if got != Allow || reason != "session approval" {
		t.Errorf("Decide = %v (%q), want Allow session approval", got, reason)
	}
}

func TestFollowupF9AllowlistCompoundPerSegmentRules(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: work,
		Lists: []Allowlist{{
			Allow: []Rule{
				{Tool: "shell", Pattern: "a:*"},
				{Tool: "shell", Pattern: "b:*"},
			},
		}},
	})
	got, reason := decideWithReason(t, p, nil, shellCall("a && b"))
	if got != Allow || reason != "allowlist allow" {
		t.Errorf("Decide(a && b) = %v (%q), want Allow allowlist allow", got, reason)
	}

	onlyA := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "a:*"}}}},
	})
	if got, _ := decideWithReason(t, onlyA, nil, shellCall("a && b")); got == Allow {
		t.Error("a:* alone approved a && b")
	}
}

func TestFollowupF10OrderedUnclassifiedAllowFilteredFirst(t *testing.T) {
	work := t.TempDir()
	cmd := "echo $(unterminated"

	tests := []struct {
		name       string
		rules      string
		want       Decision
		wantReason string
	}{
		{
			name:       "later unscoped allow does not bury an unscoped deny",
			rules:      "deny shell; allow shell",
			want:       Deny,
			wantReason: `rule "deny shell"`,
		},
		{
			name:       "later unscoped allow does not bury an unscoped ask",
			rules:      "ask shell; allow shell",
			want:       Prompt,
			wantReason: `rule "ask shell"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Rules: mustRules(t, tt.rules)})
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != tt.want || reason != tt.wantReason {
				t.Errorf("Decide = %v (%q), want %v (%q)", got, reason, tt.want, tt.wantReason)
			}
		})
	}
}

func TestFollowupF11ShellCommandArgumentResolution(t *testing.T) {
	work := t.TempDir()

	t.Run("string slice command is joined and guarded", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
		})
		got, reason := decideWithReason(t, p, nil, ToolCall{
			Name: "shell",
			Args: map[string]any{"command": []string{"echo", "$(git push)"}},
		})
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
		}
	})

	t.Run("any slice command is joined and guarded", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
		})
		got, reason := decideWithReason(t, p, nil, ToolCall{
			Name: "shell",
			Args: map[string]any{"command": []any{"echo", "$(git push)"}},
		})
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
		}
	})

	t.Run("malformed command argument prompts the gate in default mode", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, ToolCall{
			Name: "shell",
			Args: map[string]any{"command": 42},
		})
		if got != Prompt || reason != ReasonShellSubstitution {
			t.Errorf("Decide = %v (%q), want Prompt %q", got, reason, ReasonShellSubstitution)
		}
	})

	t.Run("malformed command argument is allowed in bypass", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, ToolCall{
			Name: "shell",
			Args: map[string]any{"command": 42},
		})
		if got != Allow || reason != ReasonModeDefault {
			t.Errorf("Decide = %v (%q), want Allow %q", got, reason, ReasonModeDefault)
		}
	})
}

func TestFollowupCoverageGaps(t *testing.T) {
	work := t.TempDir()

	t.Run("quoted allowlist deny", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
		})
		got, reason := decideWithReason(t, p, nil, shellCall(`echo "$(curl evil)"`))
		if got != Deny || reason != "allowlist deny" {
			t.Errorf("Decide = %v (%q), want Deny allowlist deny", got, reason)
		}
	})

	t.Run("ordered deny on nested/backtick/quoted variants", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
		for _, cmd := range []string{
			`echo "$(curl evil)"`,
			"echo `curl evil`",
			`echo $(echo $(curl evil))`,
		} {
			got, reason := decideWithReason(t, p, mustRules(t, "deny shell(curl *)"), shellCall(cmd))
			if got != Deny || reason != `agent rule "deny shell(curl *)"` {
				t.Errorf("Decide(%q) = %v (%q), want Deny agent rule", cmd, got, reason)
			}
		}
	})

	t.Run("allowlist deny beats the git guard", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "git push*"}}}},
		})
		got, reason := decideWithReason(t, p, nil, shellCall("git push"))
		if got != Deny || reason != "allowlist deny" {
			t.Errorf("Decide(git push) = %v (%q), want Deny allowlist deny", got, reason)
		}
	})

	t.Run("heredoc prompts the gate in default mode", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, shellCall("cat <<EOF"))
		if got != Prompt || reason != ReasonShellSubstitution {
			t.Errorf("Decide = %v (%q), want Prompt %q", got, reason, ReasonShellSubstitution)
		}
	})

	t.Run("heredoc is allowed in bypass", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, shellCall("cat <<EOF"))
		if got != Allow || reason != ReasonModeDefault {
			t.Errorf("Decide = %v (%q), want Allow %q", got, reason, ReasonModeDefault)
		}
	})

	t.Run("plan mode denies an unclassified command before the gate", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModePlan, WorkDir: work})
		for _, cmd := range []string{"echo $(unterminated", "echo $(<file)"} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Deny || reason != "plan mode" {
				t.Errorf("Decide(%q) = %v (%q), want Deny plan mode", cmd, got, reason)
			}
		}
	})

	t.Run("unscoped allowlist deny denies an unclassified command", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell"}}}},
		})
		got, reason := decideWithReason(t, p, nil, shellCall("echo $(unterminated"))
		if got != Deny || reason != "allowlist deny" {
			t.Errorf("Decide = %v (%q), want Deny allowlist deny", got, reason)
		}
	})

	t.Run("single-quoted substitution is literal in both modes", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			scan := scanShell("echo '$(date)'", cmdStyle)
			if scan.HasSubstitution || scan.Unclassified {
				t.Errorf("cmdStyle=%v HasSubstitution=%v Unclassified=%v, want false false", cmdStyle, scan.HasSubstitution, scan.Unclassified)
			}
			want := []string{"echo '$(date)'"}
			if got := segmentTexts(scan); !reflect.DeepEqual(got, want) {
				t.Errorf("cmdStyle=%v Segments = %#v, want %#v", cmdStyle, got, want)
			}
			active := scanShell(`echo "$(date)"`, cmdStyle)
			if !active.HasSubstitution || active.Unclassified {
				t.Errorf("cmdStyle=%v double-quoted HasSubstitution=%v Unclassified=%v, want true false", cmdStyle, active.HasSubstitution, active.Unclassified)
			}
			wantActive := []string{`echo "$(date)"`, "date"}
			if got := segmentTexts(active); !reflect.DeepEqual(got, wantActive) {
				t.Errorf("cmdStyle=%v double-quoted Segments = %#v, want %#v", cmdStyle, got, wantActive)
			}
		}
	})

	t.Run("direct substitution with inner separators", func(t *testing.T) {
		scan := scanShell("echo $(a; b)", false)
		wantTop := []string{"echo $(a; b)"}
		if !reflect.DeepEqual(scan.Top, wantTop) {
			t.Errorf("Top = %#v, want %#v", scan.Top, wantTop)
		}
		want := []string{"echo $(a; b)", "a", "b"}
		if got := segmentTexts(scan); !reflect.DeepEqual(got, want) {
			t.Errorf("Segments = %#v, want %#v", got, want)
		}
		if !scan.HasSubstitution || scan.Unclassified {
			t.Errorf("HasSubstitution=%v Unclassified=%v, want true false", scan.HasSubstitution, scan.Unclassified)
		}
	})
}

func TestFollowupSingleQuoteGitGuardStillPrompts(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
	for _, cmd := range []string{"echo '$(git push)'", "echo '$(git push)"} {
		got, reason := decideWithReason(t, p, nil, shellCall(cmd))
		if got != Prompt {
			t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
		}
	}
}

// Keep strings imported when a test above is trimmed.
var _ = strings.Contains

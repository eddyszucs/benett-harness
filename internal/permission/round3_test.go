package permission

import (
	"reflect"
	"strings"
	"testing"
)

func TestRound3H1EscapedRedirection(t *testing.T) {
	t.Run("POSIX escaped greater-than before ampersand splits", func(t *testing.T) {
		got := scanShell(`echo \>& rm -rf /`, false).Top
		want := []string{`echo \>`, "rm -rf /"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Top = %#v, want %#v", got, want)
		}
	})

	// The policy runs the platform shell model: the escaped redirection is
	// "\>" on POSIX and "^>" in the cmd.exe model. The POSIX core rule is
	// pinned above and is also covered by the platform-specific command.
	escapedRedir := func() string {
		if platformCmdStyle() {
			return `echo ^>& rm -rf /`
		}
		return `echo \>& rm -rf /`
	}

	t.Run("allow echo:* must prompt", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
		cmd := escapedRedir()
		got, reason := decideWithReason(t, p, nil, shellCall(cmd))
		if got != Prompt {
			t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
		}
	})

	t.Run("deny rm:* denies", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "rm:*"}}}},
		})
		cmd := escapedRedir()
		got, reason := decideWithReason(t, p, nil, shellCall(cmd))
		if got != Deny || reason != "allowlist deny" {
			t.Errorf("Decide(%q) = %v (%q), want Deny allowlist deny", cmd, got, reason)
		}
	})

	t.Run("cmd caret escaped greater-than before ampersand splits", func(t *testing.T) {
		got := scanShell(`echo ^>& calc`, true).Top
		want := []string{`echo ^>`, "calc"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Top = %#v, want %#v", got, want)
		}
	})

	t.Run("POSIX escaped redirection substitution is never allowed", func(t *testing.T) {
		cmd := `echo \>& $(echo g)it push`
		if scan := scanShell(cmd, false); !scan.Unclassified {
			t.Errorf("POSIX scan Unclassified = false, want true: %#v", segmentTexts(scan))
		}
	})

	t.Run("cmd caret escaped redirection substitution prompts in default mode", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, shellCall(`echo ^>& $(echo g)it push`))
		if got == Allow {
			t.Fatalf("Decide = Allow in default mode: %q", reason)
		}
		if got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt", got, reason)
		}
	})
}

func TestRound3H2CommandWordOpacity(t *testing.T) {
	work := t.TempDir()
	// The substitution guard prompts in the asking modes; bypass mode
	// auto-approves an unclassified command, so the guard assertions run
	// in default mode.
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

	commands := []string{
		`>/dev/null $(echo g)it push`,
		`( $(echo g)it push )`,
		`if true; then $(echo g)it push; fi`,
		`env $(echo g)it push`,
		`sh -c "$(echo g)it push"`,
		`X=; env ${X}git push`,
	}
	for _, cmd := range commands {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
			if reason != ReasonShellSubstitution && reason != "git guard" {
				t.Errorf("reason = %q, want the substitution guard or git guard", reason)
			}
		})
	}

	t.Run("controls stay classified", func(t *testing.T) {
		for _, cmd := range []string{"echo $(date)", "x=$(git push)"} {
			for _, cmdStyle := range []bool{false, true} {
				if scan := scanShell(cmd, cmdStyle); scan.Unclassified {
					t.Errorf("cmdStyle=%v %q Unclassified = true, want false", cmdStyle, cmd)
				}
			}
		}
	})

	t.Run("x=$(git push) still prompts the git guard", func(t *testing.T) {
		allowGit := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}
		bp := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{allowGit}})
		got, reason := decideWithReason(t, bp, nil, shellCall("x=$(git push)"))
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
		}
	})

	t.Run("plain env git push stays classified and git-guarded", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			if scan := scanShell("env git push", cmdStyle); scan.Unclassified {
				t.Errorf("cmdStyle=%v env git push Unclassified = true, want false", cmdStyle)
			}
		}
		allowGit := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}
		bp := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{allowGit}})
		got, reason := decideWithReason(t, bp, nil, shellCall("env git push"))
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
		}
	})
}

func TestRound3H3CmdHashAndNewlines(t *testing.T) {
	t.Run("cmd hash is an ordinary character", func(t *testing.T) {
		scan := scanShell("#.bat & echo ok", true)
		want := []string{"#.bat", "echo ok"}
		if !reflect.DeepEqual(scan.Top, want) {
			t.Errorf("Top = %#v, want %#v", scan.Top, want)
		}
		if scan.Unclassified {
			t.Error("Unclassified = true, want false")
		}
	})

	t.Run("echo:* does not approve the whole cmd hash command", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
		got, _ := decideWithReason(t, p, nil, shellCall("#.bat & echo ok"))
		if got == Allow {
			t.Error("Decide = Allow: echo:* approved #.bat as well")
		}
	})

	t.Run("cmd newline resets double quote state", func(t *testing.T) {
		scan := scanShell("echo \"open\nrm -rf /", true)
		want := []string{`echo "open`, "rm -rf /"}
		if !reflect.DeepEqual(scan.Top, want) {
			t.Errorf("Top = %#v, want %#v", scan.Top, want)
		}
		if scan.Unclassified {
			t.Error("Unclassified = true, want false")
		}
	})

	t.Run("POSIX multiline quoted string still spans", func(t *testing.T) {
		cmd := "echo \"open\nrm -rf /\""
		scan := scanShell(cmd, false)
		want := []string{cmd}
		if !reflect.DeepEqual(scan.Top, want) {
			t.Errorf("Top = %#v, want %#v", scan.Top, want)
		}
		if scan.Unclassified {
			t.Error("Unclassified = true, want false")
		}
	})
}

func TestRound3H4RedirectionOperators(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
	})
	t.Run("git <> file reset --hard", func(t *testing.T) {
		got, reason := decideWithReason(t, p, nil, shellCall("git <> file reset --hard"))
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
		}
	})
	// R4-9: '&' and '|' separate commands in the cmd.exe model, so these
	// POSIX operators are checked with the POSIX scanner and guard; the
	// policy assertion runs on hosts using the POSIX model.
	for _, cmd := range []string{
		"git >| file push",
		"git >>| file push",
		"git &>| file push",
	} {
		t.Run(cmd, func(t *testing.T) {
			if !posixSegmentIsGitWrite(cmd) {
				t.Errorf("POSIX scanner/guard missed %q", cmd)
			}
			if !platformCmdStyle() {
				got, reason := decideWithReason(t, p, nil, shellCall(cmd))
				if got != Prompt || reason != "git guard" {
					t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
				}
			}
		})
	}
}

func TestRound3H5CmdVariableForms(t *testing.T) {
	tests := []struct {
		name     string
		command  string
		cmdStyle bool
		unclass  bool
	}{
		{name: "tilde substring command word", command: `%X:~0,3% push`, cmdStyle: true, unclass: true},
		{name: "executor argument percent", command: `cmd /c %X% push`, cmdStyle: true, unclass: true},
		{name: "assignment percent", command: `X=%g% true`, cmdStyle: true, unclass: true},
		{name: "argument position stays classified", command: `echo %VAR%`, cmdStyle: true, unclass: false},
		{name: "set line stays classified", command: `set "X=git"`, cmdStyle: true, unclass: false},
		{name: "POSIX percent literal", command: `%X:~0,3% push`, cmdStyle: false, unclass: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := scanShell(tt.command, tt.cmdStyle).Unclassified; got != tt.unclass {
				t.Errorf("Unclassified = %v, want %v", got, tt.unclass)
			}
		})
	}

	if platformCmdStyle() {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		for _, cmd := range []string{`set "X=git"; %X:~0,3% push`, `cmd /c %X% push`} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		}
	}
}

func TestRound3H6NestedArithmetic(t *testing.T) {
	t.Run("nested arithmetic with a substitution", func(t *testing.T) {
		cmd := "echo $((1+$((2+$(git push)))))"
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
	})

	t.Run("pure nested arithmetic stays classified", func(t *testing.T) {
		cmd := "echo $((1+$((2+3))))"
		scan := scanShell(cmd, false)
		if scan.HasSubstitution || scan.Unclassified {
			t.Errorf("HasSubstitution=%v Unclassified=%v, want false false", scan.HasSubstitution, scan.Unclassified)
		}
		if got := segmentTexts(scan); !reflect.DeepEqual(got, []string{cmd}) {
			t.Errorf("Segments = %#v, want one", got)
		}
	})
}

func TestRound3H7F11Residuals(t *testing.T) {
	work := t.TempDir()

	t.Run("unscoped allowlist allow does not approve malformed command", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell"}}}},
		})
		got, reason := decideWithReason(t, p, nil, ToolCall{
			Name: "shell",
			Args: map[string]any{"command": 42},
		})
		if got != Prompt || reason != ReasonShellSubstitution {
			t.Errorf("Decide = %v (%q), want Prompt %q", got, reason, ReasonShellSubstitution)
		}
	})

	t.Run("ordered rules evaluate every element of a command slice", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		call := ToolCall{
			Name: "shell",
			Args: map[string]any{"command": []string{"echo ok", "rm -rf /"}},
		}
		got, reason := decideWithReason(t, p, mustRules(t, "allow shell(echo *)"), call)
		if got == Allow {
			t.Fatalf("Decide = Allow (%q): a later slice element was not evaluated", reason)
		}
		if got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt", got, reason)
		}
	})
}

func TestRound3LowFixes(t *testing.T) {
	t.Run("word start after closing paren and redirection operators", func(t *testing.T) {
		cases := map[string]string{
			"echo )#comment": "echo )",
			"echo >#comment": "echo >",
			"echo <#comment": "echo <",
		}
		for cmd, want := range cases {
			scan := scanShell(cmd, false)
			if got := segmentTexts(scan); !reflect.DeepEqual(got, []string{want}) {
				t.Errorf("%q Segments = %#v, want one segment %q", cmd, got, want)
			}
		}
	})

	t.Run("IFS expansion leaves a longer variable name alone", func(t *testing.T) {
		if got := expandIFS("git${IFS}push"); got != "git push" {
			t.Errorf("expandIFS(${IFS}) = %q, want a space", got)
		}
		for _, unchanged := range []string{"git$IFSpush", "git$IFSX push", "$IFS_1"} {
			if got := expandIFS(unchanged); got != unchanged {
				t.Errorf("expandIFS(%q) = %q, want unchanged", unchanged, got)
			}
		}
		if got := expandIFS("git$IFS push"); got != "git  push" {
			t.Errorf(`expandIFS("git$IFS push") = %q, want two spaces`, got)
		}
	})

	t.Run("IFS-like variable in command word prompts the gate", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		for _, cmd := range []string{"git$IFSX push", "git$IFSpush"} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt || reason != ReasonShellSubstitution {
				t.Errorf("Decide(%q) = %v (%q), want Prompt %q", cmd, got, reason, ReasonShellSubstitution)
			}
		}
	})
}

// posixSegmentIsGitWrite reports whether the POSIX scanner finds a git write
// in cmd. Several redirection tests are POSIX-only because the cmd.exe model
// treats '&' and '|' as separators.
func posixSegmentIsGitWrite(cmd string) bool {
	for _, seg := range scanShell(cmd, false).Segments {
		if segmentIsGitWrite(seg.Words, seg.WordHasQuote...) {
			return true
		}
	}
	return false
}

func TestRound4_1ExecutorNormalization(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

	commands := []string{
		`(env $(echo g)it push)`,
		`(sh -c "$(echo g)it push")`,
		`powershell.exe -Command "$(echo g)it push"`,
		`env.exe $(echo g)it push`,
		`/bin/bash -c "$(echo g)it push"`,
		`/usr/bin/env $(echo g)it push`,
		`bash.exe -c "$(echo g)it push"`,
		`/bin/sh -c "$(echo g)it push"`,
		`busybox sh -c "$(echo g)it push"`,
		`setsid $(echo g)it push`,
		`stdbuf -o0 $(echo g)it push`,
	}
	for _, cmd := range commands {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}

	t.Run("cmd.exe percent argument", func(t *testing.T) {
		cmd := `cmd.exe /c %X% push`
		if scan := scanShell(cmd, true); !scan.Unclassified {
			t.Errorf("cmdStyle scan Unclassified = false, want true: %#v", segmentTexts(scan))
		}
		if platformCmdStyle() {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide = %v (%q), want Prompt", got, reason)
			}
		}
	})
}

func TestRound4_2ConcatenatedExpansion(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	for _, cmd := range []string{
		`echo $(echo g)it`,
		`echo x$(date)`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}

	t.Run("pure expansion controls stay classified", func(t *testing.T) {
		for _, cmd := range []string{"echo $(date)", "echo $HOME"} {
			for _, cmdStyle := range []bool{false, true} {
				if scan := scanShell(cmd, cmdStyle); scan.Unclassified {
					t.Errorf("cmdStyle=%v %q Unclassified = true, want false", cmdStyle, cmd)
				}
			}
		}
		if scan := scanShell("echo '$(date)'", false); scan.Unclassified {
			t.Error("POSIX echo '$(date)' Unclassified = true, want false")
		}
	})
}

func TestRound4_3ExecutorRawArgumentScan(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	for _, cmd := range []string{
		`sh -c '$(echo g)it push'`,
		`bash -c '$(echo g)it push'`,
		`sh -c 'echo $HOME'`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}

	t.Run("controls stay classified", func(t *testing.T) {
		for _, cmd := range []string{`sh -c 'echo hi'`, `bash -c "echo hi"`} {
			for _, cmdStyle := range []bool{false, true} {
				if scan := scanShell(cmd, cmdStyle); scan.Unclassified {
					t.Errorf("cmdStyle=%v %q Unclassified = true, want false", cmdStyle, cmd)
				}
			}
		}
	})
}

func TestRound4_4ReservedWords(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	for _, cmd := range []string{
		`time -p $(echo g)it push`,
		`time -- $(echo g)it push`,
		`coproc $(echo g)it push`,
		`case x in a) $(echo g)it push;; esac`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}

	t.Run("if then echo substitution control stays classified", func(t *testing.T) {
		cmd := "if true; then echo $(date); fi"
		for _, cmdStyle := range []bool{false, true} {
			scan := scanShell(cmd, cmdStyle)
			if scan.Unclassified {
				t.Errorf("cmdStyle=%v Unclassified = true, want false: %#v", cmdStyle, segmentTexts(scan))
			}
		}
	})
}

func TestRound4_5AmpersandAppendRedirection(t *testing.T) {
	for _, cmd := range []string{
		`git &>> file push`,
		`git &>> file reset --hard`,
		`git &>>> file push`,
		`git &>>| file push`,
	} {
		t.Run(cmd, func(t *testing.T) {
			if !posixSegmentIsGitWrite(cmd) {
				t.Errorf("POSIX scanner/guard did not find a git write in %q: %#v", cmd, segmentTexts(scanShell(cmd, false)))
			}
			if !platformCmdStyle() {
				work := t.TempDir()
				p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeBypass,
					WorkDir: work,
					Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
				})
				got, reason := decideWithReason(t, p, nil, shellCall(cmd))
				if got != Prompt || reason != "git guard" {
					t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
				}
			}
		})
	}
}

func TestRound4_6QuotedRedirectionTargets(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
	})
	for _, cmd := range []string{
		`git >">" push`,
		`git 2>"|" push`,
		`git > "|" push`,
		`git >/dev/null push`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		})
	}

	t.Run("quote flag stays aligned with words", func(t *testing.T) {
		scan := scanShell(`git >">" push`, false)
		if len(scan.Segments) != 1 {
			t.Fatalf("segments = %#v, want one", segmentTexts(scan))
		}
		seg := scan.Segments[0]
		wantWords := []string{"git", ">>", "push"}
		if !reflect.DeepEqual(seg.Words, wantWords) {
			t.Errorf("Words = %#v, want %#v", seg.Words, wantWords)
		}
		wantQuote := []bool{false, true, false}
		if !reflect.DeepEqual(seg.WordHasQuote, wantQuote) {
			t.Errorf("WordHasQuote = %#v, want %#v", seg.WordHasQuote, wantQuote)
		}
	})
}

func TestRound4_7CmdVarCharset(t *testing.T) {
	cases := []string{`%A-B% push`, `%ProgramFiles(x86)% push`, `%X:~0,3% push`}
	for _, cmd := range cases {
		t.Run("core "+cmd, func(t *testing.T) {
			if scan := scanShell(cmd, true); !scan.Unclassified {
				t.Errorf("cmdStyle Unclassified = false, want true")
			}
		})
	}

	if platformCmdStyle() {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, shellCall(`set "A-B=git"; %A-B% push`))
		if got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt", got, reason)
		}
	}
}

func TestRound4_8GitSubcommandSlotExpansion(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
	})

	for _, cmd := range []string{
		`git $X push`,
		`git ${X} push`,
		`git $IFS'push'`,
		`git $IFS"push"`,
		`git ${IFS:-}push`,
		`git %X% push`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		})
	}

	t.Run("expansion after subcommand stays harmless", func(t *testing.T) {
		for _, cmd := range []string{`git log $BRANCH`, `git status $X`} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Allow {
				t.Errorf("Decide(%q) = %v (%q), want Allow", cmd, got, reason)
			}
		}
	})

	t.Run("guarded controls stay guarded", func(t *testing.T) {
		for _, cmd := range []string{`git -c x=y commit`, `git --format=%H log`} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		}
	})
}

func TestRound4_9CmdSeparators(t *testing.T) {
	t.Run("cmd &> splits", func(t *testing.T) {
		got := scanShell("echo ok &> out calc", true).Top
		want := []string{"echo ok", "> out calc"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Top = %#v, want %#v", got, want)
		}
		posix := scanShell("echo ok &> out calc", false).Top
		if !reflect.DeepEqual(posix, []string{"echo ok &> out calc"}) {
			t.Errorf("POSIX Top = %#v, want one segment", posix)
		}
	})

	t.Run("cmd >| splits", func(t *testing.T) {
		got := scanShell("echo >| out calc", true).Top
		want := []string{"echo >", "out calc"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Top = %#v, want %#v", got, want)
		}
	})

	t.Run("cmd &> command with substitution prompts", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		got, reason := decideWithReason(t, p, nil, shellCall("echo ok &> out $(echo g)it push"))
		if got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt", got, reason)
		}
	})
}

func TestRound4_10OrderedMalformed(t *testing.T) {
	work := t.TempDir()
	call := ToolCall{Name: "shell", Args: map[string]any{"command": 42}}

	t.Run("allow shell does not approve a malformed command", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Rules:   mustRules(t, "allow shell"),
		})
		got, reason := decideWithReason(t, p, nil, call)
		if got != Prompt || reason != ReasonShellSubstitution {
			t.Errorf("Decide = %v (%q), want Prompt %q", got, reason, ReasonShellSubstitution)
		}
	})

	t.Run("deny shell still denies a malformed command", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Rules:   mustRules(t, "deny shell"),
		})
		got, reason := decideWithReason(t, p, nil, call)
		if got != Deny || reason != `rule "deny shell"` {
			t.Errorf("Decide = %v (%q), want Deny rule", got, reason)
		}
	})
}

func TestRound4LowFixes(t *testing.T) {
	t.Run("cmd newline resets singleQuoted state", func(t *testing.T) {
		cmd := "echo 'x\n$(echo g)it push"
		scan := scanShell(cmd, true)
		if !scan.HasSubstitution || !scan.Unclassified {
			t.Errorf("HasSubstitution=%v Unclassified=%v, want true true", scan.HasSubstitution, scan.Unclassified)
		}
		wantSegs := []string{
			"echo 'x",
			"$(echo g)it push",
			"echo g",
		}
		if got := segmentTexts(scan); !reflect.DeepEqual(got, wantSegs) {
			t.Errorf("Segments = %#v, want %#v", got, wantSegs)
		}
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		if got, reason := decideWithReason(t, p, nil, shellCall(cmd)); got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt", got, reason)
		}
	})

	t.Run("deep arithmetic recursion is capped", func(t *testing.T) {
		const depth = 200
		cmd := "echo " + strings.Repeat("$((", depth) + "$(id)" + strings.Repeat("))", depth)
		scan := scanShell(cmd, false)
		if !scan.Unclassified {
			t.Error("Unclassified = false, want true")
		}
		if got := segmentTexts(scan); !reflect.DeepEqual(got, []string{cmd}) {
			t.Errorf("deep nested segments = %#v, want only the outer segment (recursion capped)", got)
		}
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		if got, reason := decideWithReason(t, p, nil, shellCall(cmd)); got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt", got, reason)
		}
	})
}

func TestRound5_1CmdDuplicateRedirection(t *testing.T) {
	t.Run("cmd 2>&1 stays one segment", func(t *testing.T) {
		for _, cmd := range []string{"git 2>&1 push", "git >&2 push", "echo 2>&1"} {
			scan := scanShell(cmd, true)
			if len(scan.Top) != 1 || scan.Top[0] != cmd {
				t.Errorf("cmd Top(%q) = %#v, want one segment", cmd, scan.Top)
			}
		}
	})

	t.Run("bare &> still splits in cmd", func(t *testing.T) {
		got := scanShell("echo ok &> out calc", true).Top
		want := []string{"echo ok", "> out calc"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("cmd Top = %#v, want %#v", got, want)
		}
	})

	t.Run("cmd duplicate redirection git writes prompt", func(t *testing.T) {
		work := t.TempDir()
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
		})
		for _, cmd := range []string{"git 2>&1 push", "git >&2 push"} {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		}
	})
}

func TestRound5_2ExecutorDollarTrigger(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	for _, cmd := range []string{
		`sh -c '$1 push' sh git`,
		`sh -c '$@' sh git push`,
		`sh -c "\$1 push" sh git`,
		`sh -c '$1 $2' sh rm -rf /`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}

	t.Run("plain interpreter control stays classified", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			if scan := scanShell(`sh -c 'echo hi'`, cmdStyle); scan.Unclassified {
				t.Errorf("cmdStyle=%v Unclassified = true, want false", cmdStyle)
			}
		}
	})
}

func TestRound5_3NormalizeMetachars(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	for _, cmd := range []string{
		`X=git; env>/dev/null $X push`,
		`env>out $X push`,
		`sh>/dev/null -c '$1 push' sh git`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}
}

func TestRound5_4StrictCaseAndAttachedTime(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	for _, cmd := range []string{
		`X=git; case x in a) $X push;; esac`,
		`(time $X push)`,
		`coproc p $X push`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}

	t.Run("controls stay classified", func(t *testing.T) {
		for _, cmd := range []string{
			`if true; then echo $(date); fi`,
			`echo $(date)`,
			`sh -c 'echo hi'`,
		} {
			for _, cmdStyle := range []bool{false, true} {
				if scan := scanShell(cmd, cmdStyle); scan.Unclassified {
					t.Errorf("cmdStyle=%v %q Unclassified = true, want false: %#v", cmdStyle, cmd, segmentTexts(scan))
				}
			}
		}
	})
}

func TestRound5_5CRLFSingleQuoteReset(t *testing.T) {
	cases := []string{
		"echo 'x\r\n$(echo g)it push",
		"echo 'x\r$(echo g)it push",
	}
	for _, cmd := range cases {
		t.Run(strings.ReplaceAll(cmd, "\r", `\r`), func(t *testing.T) {
			scan := scanShell(cmd, true)
			if !scan.HasSubstitution {
				t.Errorf("HasSubstitution = false, want true: %#v", segmentTexts(scan))
			}
			want := []string{"echo 'x", "$(echo g)it push", "echo g"}
			if got := segmentTexts(scan); !reflect.DeepEqual(got, want) {
				t.Errorf("Segments = %#v, want %#v", got, want)
			}
		})
	}
}

func TestRound6StrictKeywordAnywhere(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

	for _, cmd := range []string{
		`X=git; if true; then case x in a) $X push;; esac; fi`,
		`X=git; { case x in a) $X push;; esac; }`,
		`X=git; ! case x in a) $X push;; esac`,
		`X=git; ( case x in a) $X push;; esac )`,
		`X=git; time case x in a) $X push;; esac`,
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, p, nil, shellCall(cmd))
			if got == Allow {
				t.Fatalf("Decide(%q) = Allow in default mode: strict keyword not seen after prefix", cmd)
			}
			if got != Prompt {
				t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
			}
		})
	}

	t.Run("controls stay classified", func(t *testing.T) {
		for _, cmd := range []string{
			`if true; then echo $(date); fi`,
			`echo $(date)`,
			`echo case closed`,
			`echo $HOME`,
		} {
			for _, cmdStyle := range []bool{false, true} {
				if scan := scanShell(cmd, cmdStyle); scan.Unclassified {
					t.Errorf("cmdStyle=%v %q Unclassified = true, want false: %#v", cmdStyle, cmd, segmentTexts(scan))
				}
			}
		}
	})

	t.Run("keyword followed by an opaque word prompts fail-closed", func(t *testing.T) {
		got, reason := decideWithReason(t, p, nil, shellCall(`echo case $(date)`))
		if got != Prompt {
			t.Errorf("Decide = %v (%q), want Prompt (accepted fail-closed false positive)", got, reason)
		}
	})
}

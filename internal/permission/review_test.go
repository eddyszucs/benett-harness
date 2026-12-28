package permission

import (
	"reflect"
	"testing"
)

func TestReviewB1CmdArithmetic(t *testing.T) {
	t.Run("cmdStyle arithmetic is unclassified and scanning continues", func(t *testing.T) {
		scan := scanShell("echo $((1&calc )) && echo ok", true)
		if !scan.Unclassified {
			t.Error("Unclassified = false, want true for cmdStyle arithmetic")
		}
		if len(scan.Top) != 2 || scan.Top[1] != "echo ok" {
			t.Errorf("Top = %#v, want two segments ending in echo ok", scan.Top)
		}
		if scan2 := scanShell("echo $((1&git push & x))", true); !scan2.Unclassified {
			t.Error("Unclassified = false, want true for cmdStyle arithmetic with git")
		}
	})

	t.Run("POSIX arithmetic stays classified", func(t *testing.T) {
		for _, cmd := range []string{"echo $((1+2))", "echo $((1+$((2+3))))"} {
			scan := scanShell(cmd, false)
			if scan.Unclassified || scan.HasSubstitution {
				t.Errorf("%q Unclassified=%v HasSubstitution=%v, want false false", cmd, scan.Unclassified, scan.HasSubstitution)
			}
		}
	})

	if platformCmdStyle() {
		work := t.TempDir()
		bypass := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
		defaultMode := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
		for _, cmd := range []string{"echo $((1&calc ))", "echo $((1&git push & x))"} {
			if got, reason := decideWithReason(t, defaultMode, nil, shellCall(cmd)); got != Prompt || reason != ReasonShellSubstitution {
				t.Errorf("default Decide(%q) = %v (%q), want Prompt %q", cmd, got, reason, ReasonShellSubstitution)
			}
			if got, reason := decideWithReason(t, bypass, nil, shellCall(cmd)); got != Allow || reason != ReasonModeDefault {
				t.Errorf("bypass Decide(%q) = %v (%q), want Allow %q", cmd, got, reason, ReasonModeDefault)
			}
		}
	}
}

func TestReviewB2AtPrefix(t *testing.T) {
	work := t.TempDir()
	allowGit := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
	})
	bypass := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})

	t.Run("@git push prompts the git guard", func(t *testing.T) {
		got, reason := decideWithReason(t, allowGit, nil, shellCall("@git push"))
		if got != Prompt || reason != "git guard" {
			t.Errorf("Decide = %v (%q), want Prompt git guard", got, reason)
		}
	})

	t.Run("@cmd percent argument is unclassified in cmdStyle", func(t *testing.T) {
		cmd := `@cmd /c %X% push`
		if scan := scanShell(cmd, true); !scan.Unclassified {
			t.Errorf("cmdStyle Unclassified = false, want true: %#v", segmentTexts(scan))
		}
		if platformCmdStyle() {
			got, reason := decideWithReason(t, bypass, nil, shellCall(cmd))
			if got != Allow || reason != ReasonModeDefault {
				t.Errorf("bypass Decide = %v (%q), want Allow %q", got, reason, ReasonModeDefault)
			}
			gate := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
			if got, reason := decideWithReason(t, gate, nil, shellCall(cmd)); got != Prompt || reason != ReasonShellSubstitution {
				t.Errorf("default Decide = %v (%q), want Prompt %q", got, reason, ReasonShellSubstitution)
			}
		}
	})

	t.Run("@sh executor raw trigger prompts", func(t *testing.T) {
		cmd := `@sh -c '$1 push' sh git`
		got, reason := decideWithReason(t, bypass, nil, shellCall(cmd))
		if got != Prompt {
			t.Errorf("Decide(%q) = %v (%q), want Prompt", cmd, got, reason)
		}
	})

	t.Run("@echo stays classified", func(t *testing.T) {
		for _, cmdStyle := range []bool{false, true} {
			scan := scanShell("@echo hi", cmdStyle)
			if scan.Unclassified {
				t.Errorf("cmdStyle=%v Unclassified = true, want false", cmdStyle)
			}
			if len(scan.Segments) != 1 {
				t.Fatalf("cmdStyle=%v segments = %#v, want one", cmdStyle, segmentTexts(scan))
			}
			wantWords := []string{"@echo", "hi"}
			if !reflect.DeepEqual(scan.Segments[0].Words, wantWords) {
				t.Errorf("cmdStyle=%v Words = %#v, want %#v", cmdStyle, scan.Segments[0].Words, wantWords)
			}
		}
	})
}

func TestReviewB3CanonicalMatching(t *testing.T) {
	work := t.TempDir()

	t.Run("allowlist deny matches canonical words", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
		})
		for _, cmd := range []string{`c"u"rl evil`, `echo $(c"u"rl evil)`} {
			t.Run(cmd, func(t *testing.T) {
				got, reason := decideWithReason(t, p, nil, shellCall(cmd))
				if got != Deny || reason != "allowlist deny" {
					t.Errorf("Decide(%q) = %v (%q), want Deny allowlist deny", cmd, got, reason)
				}
			})
		}
	})

	t.Run("ordered deny and ask match canonical words", func(t *testing.T) {
		deny := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeBypass,
			WorkDir: work,
			Rules:   mustRules(t, "deny shell(curl *)"),
		})
		got, reason := decideWithReason(t, deny, nil, shellCall(`c"u"rl evil`))
		if got != Deny || reason != `rule "deny shell(curl *)"` {
			t.Errorf("deny Decide = %v (%q), want Deny rule", got, reason)
		}
		ask := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Rules:   mustRules(t, "ask shell(curl *)"),
		})
		got, reason = decideWithReason(t, ask, nil, shellCall(`c"u"rl evil`))
		if got != Prompt || reason != `rule "ask shell(curl *)"` {
			t.Errorf("ask Decide = %v (%q), want Prompt rule", got, reason)
		}
	})

	t.Run("canonical allow matches the executed words", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
		})
		got, reason := decideWithReason(t, p, nil, shellCall(`e"c"ho hi`))
		if got != Allow || reason != "allowlist allow" {
			t.Errorf("allowlist Decide = %v (%q), want Allow allowlist allow", got, reason)
		}
		ordered := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Rules:   mustRules(t, "allow shell(echo *)"),
		})
		got, reason = decideWithReason(t, ordered, nil, shellCall(`e"c"ho hi`))
		if got != Allow || reason != `rule "allow shell(echo *)"` {
			t.Errorf("ordered Decide = %v (%q), want Allow rule", got, reason)
		}
	})

	t.Run("quoted separator ordered control still allows", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		got, reason := decideWithReason(t, p, mustRules(t, `allow shell(*); deny shell(b*)`), shellCall(`echo "a;b"`))
		if got != Allow || reason != `agent rule "allow shell(*)"` {
			t.Errorf("Decide = %v (%q), want the allow rule", got, reason)
		}
	})

	t.Run("POSIX canonical matching core", func(t *testing.T) {
		cmd := scanShell(`c\url evil`, false)
		if len(cmd.Segments) == 0 || !matchSegmentPattern("curl:*", cmd.Segments[0]) {
			t.Errorf("POSIX canonical c\\url evil did not match curl:*: %#v", segmentTexts(cmd))
		}
		inner := scanShell(`echo $(cu'rl' evil)`, false)
		matched := false
		for _, seg := range inner.Segments {
			if matchSegmentPattern("curl:*", seg) {
				matched = true
			}
		}
		if !matched {
			t.Errorf("POSIX canonical inner cu'rl' evil did not match curl:*: %#v", segmentTexts(inner))
		}
		denyRules := mustRules(t, "deny shell(curl *)")
		if eff, _ := evalOrderedShellSegment(denyRules, "shell", segmentCandidates(cmd.Segments[0]), false); eff != EffectDeny {
			t.Errorf("ordered deny on POSIX c\\url evil = %q, want deny", eff)
		}
		askRules := mustRules(t, "ask shell(curl *)")
		if eff, _ := evalOrderedShellSegment(askRules, "shell", segmentCandidates(cmd.Segments[0]), false); eff != EffectAsk {
			t.Errorf("ordered ask on POSIX c\\url evil = %q, want ask", eff)
		}
		allow := scanShell(`e\cho hi`, false)
		if len(allow.Segments) == 0 || !matchSegmentPattern("echo:*", allow.Segments[0]) {
			t.Errorf("POSIX canonical e\\cho hi did not match echo:*: %#v", segmentTexts(allow))
		}
	})

	t.Run("cmdStyle canonical matching core", func(t *testing.T) {
		cmd := scanShell(`c^url evil`, true)
		if len(cmd.Segments) == 0 || !matchSegmentPattern("curl:*", cmd.Segments[0]) {
			t.Errorf("cmdStyle canonical c^url evil did not match curl:*: %#v", segmentTexts(cmd))
		}
		denyRules := mustRules(t, "deny shell(curl *)")
		if eff, _ := evalOrderedShellSegment(denyRules, "shell", segmentCandidates(cmd.Segments[0]), false); eff != EffectDeny {
			t.Errorf("ordered deny on cmdStyle c^url evil = %q, want deny", eff)
		}
		askRules := mustRules(t, "ask shell(curl *)")
		if eff, _ := evalOrderedShellSegment(askRules, "shell", segmentCandidates(cmd.Segments[0]), false); eff != EffectAsk {
			t.Errorf("ordered ask on cmdStyle c^url evil = %q, want ask", eff)
		}
	})

	if !platformCmdStyle() {
		t.Run("POSIX escapes and single quotes", func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:    ModeBypass,
				WorkDir: work,
				Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			})
			for _, cmd := range []string{`c\url evil`, `echo $(cu'rl' evil)`} {
				got, reason := decideWithReason(t, p, nil, shellCall(cmd))
				if got != Deny || reason != "allowlist deny" {
					t.Errorf("Decide(%q) = %v (%q), want Deny allowlist deny", cmd, got, reason)
				}
			}
			deny := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Rules: mustRules(t, "deny shell(curl *)")})
			got, reason := decideWithReason(t, deny, nil, shellCall(`c\url evil`))
			if got != Deny || reason != `rule "deny shell(curl *)"` {
				t.Errorf("ordered deny = %v (%q), want Deny rule", got, reason)
			}
			allow := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:    ModeDefault,
				WorkDir: work,
				Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
			})
			got, reason = decideWithReason(t, allow, nil, shellCall(`e\cho hi`))
			if got != Allow || reason != "allowlist allow" {
				t.Errorf("POSIX canonical allow = %v (%q), want Allow allowlist allow", got, reason)
			}
		})
	}

	if platformCmdStyle() {
		t.Run("cmdStyle caret escapes", func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:    ModeBypass,
				WorkDir: work,
				Lists:   []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			})
			got, reason := decideWithReason(t, p, nil, shellCall(`c^url evil`))
			if got != Deny || reason != "allowlist deny" {
				t.Errorf("Decide = %v (%q), want Deny allowlist deny", got, reason)
			}
			deny := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Rules: mustRules(t, "deny shell(curl *)")})
			got, reason = decideWithReason(t, deny, nil, shellCall(`c^url evil`))
			if got != Deny || reason != `rule "deny shell(curl *)"` {
				t.Errorf("ordered deny = %v (%q), want Deny rule", got, reason)
			}
			ask := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Rules: mustRules(t, "ask shell(curl *)")})
			got, reason = decideWithReason(t, ask, nil, shellCall(`c^url evil`))
			if got != Prompt || reason != `rule "ask shell(curl *)"` {
				t.Errorf("ordered ask = %v (%q), want Prompt rule", got, reason)
			}
		})
	}
}

func TestReviewB4GitSubcommandCase(t *testing.T) {
	work := t.TempDir()
	allowGit := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
	})
	for _, cmd := range []string{
		"git PUSH",
		"git COMMIT -m x",
		"git CHECKOUT -b x",
		"git BRANCH -D y",
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, allowGit, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		})
	}
	for _, cmd := range []string{"git Log", "git STATUS"} {
		t.Run("control "+cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, allowGit, nil, shellCall(cmd))
			if got != Allow {
				t.Errorf("Decide(%q) = %v (%q), want Allow", cmd, got, reason)
			}
		})
	}
}

func TestReviewB5ConditionalWriteFlags(t *testing.T) {
	work := t.TempDir()
	allowGit := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: work,
		Lists:   []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}},
	})
	for _, cmd := range []string{
		"git switch --create x",
		"git switch --force-create x",
		"git branch -f main HEAD~1",
		"git branch -M a b",
		"git branch --force main",
	} {
		t.Run(cmd, func(t *testing.T) {
			got, reason := decideWithReason(t, allowGit, nil, shellCall(cmd))
			if got != Prompt || reason != "git guard" {
				t.Errorf("Decide(%q) = %v (%q), want Prompt git guard", cmd, got, reason)
			}
		})
	}
}

package factories

import (
	"strings"
	"testing"
	"time"
)

func traceFixture() []TraceEvent {
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	return []TraceEvent{
		{At: start, Kind: KindPrompt, Summary: "fix the bug in the parser",
			Data: map[string]any{"origin": "user"}},
		{At: start.Add(time.Second), Kind: KindTool, Summary: "write_file before src/main.go",
			Data: map[string]any{
				"callID": "c1", "tool": "write_file", "phase": "before",
				"paths": []any{"src/main.go"},
			}},
		{At: start.Add(2 * time.Second), Kind: KindResult, Summary: "go test ./... -> exit 0",
			Data: map[string]any{
				"callID": "c2", "command": "go test ./...", "exit": float64(0), "output": "ok",
			}},
	}
}

func TestTheInterviewIsAtMostEightQuestions(t *testing.T) {
	if len(InterviewQuestions) > 8 {
		t.Fatalf("the interview has %d questions", len(InterviewQuestions))
	}
	prompt := InterviewPrompt("branch, edit and test")
	if !strings.Contains(prompt, "The user already provided: branch, edit and test") {
		t.Errorf("the prompt lost the detail the user gave:\n%s", prompt)
	}
	if !strings.Contains(prompt, ".benett/factories/<id>/SKILL.md") {
		t.Errorf("the prompt does not name the project library:\n%s", prompt)
	}
	if !strings.Contains(prompt, "~/.benett/factories/<id>/SKILL.md") {
		t.Errorf("the prompt does not name the user library:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Ask at most eight questions") {
		t.Errorf("the prompt does not cap the interview:\n%s", prompt)
	}
}

func TestReplayAcceptsADraftTheTraceCanProve(t *testing.T) {
	factory := testFactory(t)
	result := ReplayDraft(factory, traceFixture(), ReplayOptions{ProjectRoot: t.TempDir()})

	if !result.OK {
		t.Fatalf("the replay failed: %+v", result.Findings)
	}
	warnings := 0
	for _, finding := range result.Findings {
		if finding.Level == LevelWarning {
			warnings++
		}
	}
	if warnings != 1 {
		t.Errorf("findings = %+v, want one warning about the attested step", result.Findings)
	}
}

func TestReplayRefusesADraftThatFiresAfterTheFirstRelevantEvent(t *testing.T) {
	factory := Factory{
		ID:    "late",
		Scope: "late-job",
		// The trace has a prompt, but this rule does not match it; the
		// only trigger that fires does so at the end of the work.
		Intent: []IntentRule{{Phrases: []string{"deploy"}}},
		State: []Predicate{{
			On: "shell.result", Command: `(?i)go test`, Exit: intPtr(0),
		}},
		Closing: []ClosingStep{{Step: 1, ID: "done", Attest: true}},
	}

	result := ReplayDraft(&factory, traceFixture(), ReplayOptions{ProjectRoot: t.TempDir()})
	if result.OK {
		t.Fatal("the replay accepted a trigger that fires after the work started")
	}
	found := false
	for _, finding := range result.Findings {
		if strings.Contains(finding.Message, "after the first relevant event") {
			found = true
		}
	}
	if !found {
		t.Errorf("findings = %+v", result.Findings)
	}
}

func TestReplayRefusesAClosingStepTheTraceCannotProve(t *testing.T) {
	factory := *testFactory(t)
	factory.Closing = []ClosingStep{{
		Step: 6, ID: "lint-green",
		Verify: &Predicate{On: "shell.result", Command: `(?i)golangci-lint`, Exit: intPtr(0)},
	}}
	factory.Intent = nil
	factory.State = nil

	result := ReplayDraft(&factory, traceFixture(), ReplayOptions{ProjectRoot: t.TempDir()})
	if result.OK {
		t.Fatal("the replay accepted a closing step with no evidence")
	}
	found := false
	for _, finding := range result.Findings {
		if strings.Contains(finding.Message, "no matching evidence") {
			found = true
		}
	}
	if !found {
		t.Errorf("findings = %+v", result.Findings)
	}
}

func TestReplayRefusesADuplicatedScopeUnlessItIsAnAlternative(t *testing.T) {
	factory := testFactory(t)
	options := ReplayOptions{ProjectRoot: t.TempDir(), ActiveScopes: []string{"code-style"}}

	if result := ReplayDraft(factory, traceFixture(), options); result.OK {
		t.Fatal("the replay accepted a scope that was already active")
	}
	options.Alternative = true
	if result := ReplayDraft(factory, traceFixture(), options); !result.OK {
		t.Fatalf("the alternative was refused: %+v", result.Findings)
	}
}

func TestReplayRefusesAnEmptyTrace(t *testing.T) {
	result := ReplayDraft(testFactory(t), nil, ReplayOptions{})
	if result.OK || len(result.Findings) == 0 {
		t.Fatalf("an empty trace was accepted: %+v", result)
	}
}

func TestATraceFixtureIsParseable(t *testing.T) {
	text := TraceToJSONL(traceFixture())
	events, errs := ParseTraceJSONL(text)
	if len(errs) > 0 {
		t.Fatalf("the fixture does not parse: %v", errs)
	}
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3", len(events))
	}

	_, errs = ParseTraceJSONL("not json\n{\"at\": \"2026-12-13T10:00:00Z\", \"kind\": \"nope\", \"summary\": \"x\"}\n")
	if len(errs) != 2 {
		t.Errorf("a broken fixture produced %d errors: %v", len(errs), errs)
	}
}

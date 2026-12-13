package factories

import (
	"path/filepath"
	"testing"
	"time"
)

// eventFactory starts and closes on the same tool call: the edit of a source
// file both triggers the playbook and proves its closing step.
const eventFactory = `---
name: Edit job
description: A job that starts and closes on the edit of a source file.
metadata:
  openfactories/scope: edit-job
  openfactories/triggers:
    state:
      - id: first-edit
        on: tool
        tools: [write_file]
        path: { include: ["src/**"] }
  openfactories/closing:
    - step: 2
      id: edit-observed
      verify: { on: tool, tools: [write_file] }
---

## Steps
1. Edit the file.

## Closing steps
2. The edit of a source file is observed.
`

// A run starts at the moment of the event that fired its trigger. Starting
// it a few nanoseconds later would put the run after its own trigger, and
// the stop check drops the evidence of an event that happened before the
// run: the trigger would stop being evidence for the closing step it proves.
func TestTheEventThatStartsARunIsEvidenceForItsClosingStep(t *testing.T) {
	project := t.TempDir()
	global := t.TempDir()
	writeFactoryFile(t, global, "edit-job", eventFactory)

	clock := &testClock{at: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}
	engine, err := New(Options{
		SessionID: "event-time",
		WorkDir:   project,
		GlobalDir: global,
		StateDir:  t.TempDir(),
		Now:       clock.now,
		Log:       func(level, message string) {},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	at := time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC)
	engine.Observe(Observed{
		Kind: KindTool, Phase: "before", Tool: "write_file", CallID: "call-1",
		Input: map[string]any{"path": filepath.Join(project, "src", "main.go")},
		At:    at,
	})

	run := engine.ledger.Runs["edit-job"]
	if run == nil {
		t.Fatal("the edit did not start the factory")
	}
	if !run.ActivatedAt.Equal(at) {
		t.Fatalf("the run started at %s, want the moment of the event (%s)", run.ActivatedAt, at)
	}

	engine.TurnStart()
	if _, pending := engine.TurnEnd(); pending {
		t.Fatal("the event that started the run did not close its own verify step")
	}
	if run.Outcome != OutcomeComplete {
		t.Errorf("outcome = %q", run.Outcome)
	}
}

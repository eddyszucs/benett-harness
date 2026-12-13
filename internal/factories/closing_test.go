package factories

import (
	"strings"
	"testing"
	"time"
)

// closingEvents is a prompt and a passing test run at the given moment.
func closingEvents(at time.Time) []TimedObserved {
	return []TimedObserved{
		{At: at, Event: Observed{Kind: KindPrompt, Text: "fix the bug", At: at}},
		{At: at.Add(time.Second), Event: Observed{
			Kind: KindResult, CallID: "c1", Command: "go test ./...", Exit: 0, Output: "ok", At: at.Add(time.Second),
		}},
	}
}

func TestAVerifyStepClosesOnAnObservedResult(t *testing.T) {
	ledger := NewLedger("session")
	start := time.Now()
	run := activateForTest(t, ledger, testFactory(t), ModeExplicit, start.Add(-time.Minute))
	RecordStep(run, 7, StepAttested, "diff shown", start)

	result := StopCheck(ledger, closingEvents(start.Add(-30*time.Second)), StopCheckOptions{At: start})

	if len(result.Complete) != 1 {
		t.Fatalf("complete = %d, missing = %+v", len(result.Complete), result.Missing)
	}
	state := run.Steps[6]
	if state.Status != StepDone || state.EvidenceKind != EvidenceObserved {
		t.Errorf("step 6 = %+v", state)
	}
	if run.Outcome != OutcomeComplete {
		t.Errorf("outcome = %q", run.Outcome)
	}
	if !strings.Contains(ReportComplete(result.Complete), "6 tests-green (observed)") {
		t.Errorf("the report does not say how the step closed: %s", ReportComplete(result.Complete))
	}
}

func TestAMissingClosingStepRemindsOnceAndThenClosesIncomplete(t *testing.T) {
	ledger := NewLedger("session")
	start := time.Now()
	run := activateForTest(t, ledger, testFactory(t), ModeExplicit, start.Add(-time.Minute))
	// The tests have not run, and the model's word does not close step 6.
	// Step 7 is attested by nobody either, so both are missing.
	RecordStep(run, 6, StepDone, "I ran them", start)

	// A shell command that is not the test suite: it proves nothing.
	events := []TimedObserved{{At: start.Add(-30 * time.Second), Event: Observed{
		Kind: KindResult, CallID: "c1", Command: "ls -la", Exit: 0, Output: "a.go", At: start.Add(-30 * time.Second),
	}}}

	result := StopCheck(ledger, events, StopCheckOptions{MaxReminders: 2, At: start})
	if len(result.Missing) != 1 || len(result.Reminded) != 1 {
		t.Fatalf("missing = %d, reminded = %d", len(result.Missing), len(result.Reminded))
	}
	text := ReminderText(result.Missing, 2)
	if !strings.Contains(text, "- coding: 6 tests-green; 7 diff-shown (attest) (reminder 1 of at most 2)") {
		t.Errorf("the reminder does not name the steps:\n%s", text)
	}

	second := StopCheck(ledger, events, StopCheckOptions{MaxReminders: 2, At: start})
	if len(second.Missing) != 1 {
		t.Fatalf("the second check = %+v", second)
	}

	third := StopCheck(ledger, events, StopCheckOptions{MaxReminders: 2, At: start})
	if len(third.Incomplete) != 1 {
		t.Fatalf("a run at its reminder limit did not close: %+v", third)
	}
	if run.Outcome != OutcomeIncomplete {
		t.Errorf("outcome = %q", run.Outcome)
	}
	if !strings.Contains(ReportIncomplete(third.Incomplete), "6 tests-green") {
		t.Errorf("the report does not name the missed step: %s", ReportIncomplete(third.Incomplete))
	}
}

func TestAnUnengagedRunIsNotChecked(t *testing.T) {
	ledger := NewLedger("session")
	start := time.Now()
	run := activateForTest(t, ledger, testFactory(t), ModeIntent, start.Add(-time.Minute))
	run.Engaged = false

	result := StopCheck(ledger, closingEvents(start), StopCheckOptions{At: start})
	if len(result.Missing) != 0 || len(result.Complete) != 0 || len(result.Incomplete) != 0 {
		t.Fatalf("an unengaged run was checked: %+v", result)
	}
}

func TestASkippedStepDoesNotRemind(t *testing.T) {
	ledger := NewLedger("session")
	start := time.Now()
	run := activateForTest(t, ledger, testFactory(t), ModeExplicit, start.Add(-time.Minute))
	SkipStep(run, 6, "the suite is broken on main", start)
	RecordStep(run, 7, StepAttested, "diff shown", start)

	result := StopCheck(ledger, []TimedObserved{}, StopCheckOptions{At: start})
	if len(result.Complete) != 1 {
		t.Fatalf("a skipped step kept the run open: %+v", result)
	}
}

func TestEvidenceFromBeforeTheRunDoesNotCloseIt(t *testing.T) {
	ledger := NewLedger("session")
	start := time.Now()
	activateForTest(t, ledger, testFactory(t), ModeExplicit, start)
	RecordStep(ledger.Runs["coding"], 7, StepAttested, "shown", start)

	// The test run happened before the playbook was loaded: it is not
	// evidence for the job the playbook governs.
	events := closingEvents(start.Add(-time.Minute))

	result := StopCheck(ledger, events, StopCheckOptions{At: start})
	if len(result.Complete) != 0 {
		t.Fatal("a test run that happened before the factory was loaded closed the step")
	}
}

func TestADelegatedResultCountsAsEvidence(t *testing.T) {
	ledger := NewLedger("session")
	start := time.Now()
	run := activateForTest(t, ledger, testFactory(t), ModeExplicit, start.Add(-time.Minute))
	RecordStep(run, 7, StepAttested, "shown", start)

	events := []TimedObserved{{
		At: start.Add(-30 * time.Second),
		Event: Observed{
			Kind: KindResult, CallID: "child-1", Command: "go test ./...", Exit: 0, Output: "ok",
			Delegated: true, ChildSession: "child", At: start.Add(-30 * time.Second),
		},
	}}

	result := StopCheck(ledger, events, StopCheckOptions{At: start})
	if len(result.Complete) != 1 {
		t.Fatalf("the work of a subagent did not close the parent's step: %+v", result)
	}
}

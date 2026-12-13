package factories

import (
	"testing"
	"time"
)

func testFactory(t *testing.T) *Factory {
	t.Helper()
	factory := parseFixture(t, "coding", LayerGlobal, codingFactory)
	if !factory.Valid {
		t.Fatalf("the fixture is not valid: %v", factory.Lint)
	}
	return &factory
}

func activateForTest(t *testing.T, ledger *Ledger, factory *Factory, mode TriggerMode, at time.Time) *Run {
	t.Helper()
	result := Activate(ledger, Activation{
		Factory:   factory,
		Mode:      mode,
		Evidence:  Evidence{Rule: string(mode), Detail: "test", At: at, Mode: mode},
		Engaged:   mode == ModeExplicit,
		At:        at,
		Supersede: mode == ModeExplicit,
	})
	if result.Run == nil {
		t.Fatalf("the activation produced no run: %+v", result)
	}
	return result.Run
}

func TestActivateMakesARunAndItsSteps(t *testing.T) {
	factory := testFactory(t)
	ledger := NewLedger("session")
	run := activateForTest(t, ledger, factory, ModeIntent, time.Now())

	if run.State != RunPending {
		t.Errorf("state = %q, want pending", run.State)
	}
	if len(run.Steps) != 7 {
		t.Errorf("steps = %v, want 7", run.Steps)
	}
	if run.Factory.Hash != factory.Hash || run.Factory.Body != factory.Body {
		t.Error("the run did not snapshot the factory")
	}
	if CurrentStepNumber(run) != 1 {
		t.Errorf("the current step = %d, want 1", CurrentStepNumber(run))
	}
}

func TestActivateRefusesASecondRunOfTheSameScope(t *testing.T) {
	publisher := *testFactory(t)
	publisher.ID = "publisher"
	// The same scope: two playbooks for the same job may not be active at
	// once, whatever their ids.
	publisher.Scope = "code-style"

	coder := testFactory(t)
	ledger := NewLedger("session")
	activateForTest(t, ledger, coder, ModeIntent, time.Now())

	result := Activate(ledger, Activation{
		Factory:  &publisher,
		Mode:     ModeState,
		Evidence: Evidence{Rule: "git", Detail: "git push", At: time.Now()},
		At:       time.Now(),
	})
	if result.Run != nil {
		t.Fatal("a second factory of the same scope was activated")
	}
	if result.Candidate == nil {
		t.Fatal("the trigger was not recorded as a candidate")
	}
	if len(ledger.Candidates) != 1 {
		t.Errorf("candidates = %+v", ledger.Candidates)
	}

	// An explicit load supersedes the run that holds the scope.
	explicit := Activate(ledger, Activation{
		Factory:   &publisher,
		Mode:      ModeExplicit,
		Evidence:  Evidence{Rule: "explicit", Detail: "/factory publisher", At: time.Now()},
		Engaged:   true,
		At:        time.Now(),
		Supersede: true,
	})
	if explicit.Run == nil {
		t.Fatal("the explicit load did not activate")
	}
	held := ledger.Runs[coder.ID]
	if held.State != RunClosed || held.Outcome != OutcomeSuperseded {
		t.Errorf("the previous run = %+v, want superseded", held)
	}
}

func TestAClosedRunIsNotRearmedByATrigger(t *testing.T) {
	factory := testFactory(t)
	ledger := NewLedger("session")
	run := activateForTest(t, ledger, factory, ModeState, time.Now())
	CloseRun(run, OutcomeComplete)

	result := Activate(ledger, Activation{
		Factory:  factory,
		Mode:     ModeState,
		Evidence: Evidence{Rule: "state", Detail: "again", At: time.Now()},
		At:       time.Now(),
	})
	if result.Run != nil {
		t.Fatal("a closed run was re-armed by a trigger")
	}
	if len(ledger.Candidates) != 1 {
		t.Fatalf("the re-arm was not recorded as a candidate: %+v", ledger.Candidates)
	}

	rearmed := Activate(ledger, Activation{
		Factory:   factory,
		Mode:      ModeExplicit,
		Evidence:  Evidence{Rule: "explicit", Detail: "/factory coding", At: time.Now()},
		Engaged:   true,
		At:        time.Now(),
		Supersede: true,
	})
	if rearmed.Run == nil || rearmed.Run.State != RunPending {
		t.Fatalf("an explicit load did not re-arm the run: %+v", rearmed.Run)
	}
}

func TestOnceIsConsumedPerKey(t *testing.T) {
	ledger := NewLedger("session")
	if !ConsumeOnce(ledger, "coding", "first-edit") {
		t.Fatal("the first consumption failed")
	}
	if ConsumeOnce(ledger, "coding", "first-edit") {
		t.Fatal("the predicate fired twice")
	}
	if !ConsumeOnce(ledger, "coding", "second-edit") {
		t.Fatal("another predicate was blocked")
	}
	if !ConsumeOnce(ledger, "other", "first-edit") {
		t.Fatal("the consumption leaked across factories")
	}
}

func TestPromptKeysCollapseARetriedAdmission(t *testing.T) {
	ledger := NewLedger("session")
	key := PromptKey("s", "coding", "", "fix the bug")
	if !RememberPromptKey(ledger, key) {
		t.Fatal("the first admission was refused")
	}
	if RememberPromptKey(ledger, key) {
		t.Fatal("a retried admission was accepted")
	}
}

func TestRecordAndSkipAStep(t *testing.T) {
	factory := testFactory(t)
	ledger := NewLedger("session")
	run := activateForTest(t, ledger, factory, ModeExplicit, time.Now())

	if !RecordStep(run, 1, StepDone, "did it", time.Now()) {
		t.Fatal("the step was not recorded")
	}
	if state := run.Steps[1]; state.Status != StepDone || state.EvidenceKind != EvidenceAttested {
		t.Errorf("step 1 = %+v", state)
	}
	if !StepIsSatisfied(run, 1) {
		t.Error("a done step is not satisfied")
	}
	if RecordStep(run, 99, StepDone, "", time.Now()) {
		t.Error("a step the factory does not have was recorded")
	}

	if !SkipStep(run, 7, "not needed", time.Now()) {
		t.Fatal("the step was not skipped")
	}
	if state := run.Steps[7]; state.Status != StepSkipped || state.Reason != "not needed" {
		t.Errorf("step 7 = %+v", state)
	}
}

func TestAVerifyStepNeedsObservedEvidence(t *testing.T) {
	factory := testFactory(t)
	ledger := NewLedger("session")
	run := activateForTest(t, ledger, factory, ModeExplicit, time.Now())

	// The model says the step is done; the machine check has not run.
	RecordStep(run, 6, StepDone, "tests passed", time.Now())
	if ClosingStepSatisfied(run, run.Factory.Closing[0]) {
		t.Fatal("an attestation closed a verify step")
	}

	state := run.Steps[6]
	state.EvidenceKind = EvidenceObserved
	run.Steps[6] = state
	if !ClosingStepSatisfied(run, run.Factory.Closing[0]) {
		t.Fatal("the observed evidence did not close the step")
	}

	// An attest step closes on the word of the model.
	RecordStep(run, 7, StepAttested, "shown", time.Now())
	if !ClosingStepSatisfied(run, run.Factory.Closing[1]) {
		t.Fatal("an attested step did not close")
	}
}

func TestOrderIsStageThenActivation(t *testing.T) {
	coder := *testFactory(t)
	coder.ID = "coding"
	coder.Scope = "code-style"
	coder.Stage = StageWork

	shipper := *testFactory(t)
	shipper.ID = "publisher"
	shipper.Scope = "vcs-publish"
	shipper.Stage = StageShip

	ledger := NewLedger("session")
	start := time.Now()
	activateForTest(t, ledger, &shipper, ModeExplicit, start)
	activateForTest(t, ledger, &coder, ModeExplicit, start.Add(time.Second))

	ordered := ledger.OrderedRuns()
	if len(ordered) != 2 || ordered[0].Factory.ID != "coding" || ordered[1].Factory.ID != "publisher" {
		t.Fatalf("order = %v", []string{ordered[0].Factory.ID, ordered[1].Factory.ID})
	}
}

func TestPauseAndResumeKeepTheRun(t *testing.T) {
	run := activateForTest(t, NewLedger("session"), testFactory(t), ModeExplicit, time.Now())
	if !PauseRun(run) {
		t.Fatal("the run was not paused")
	}
	if run.State != RunPaused {
		t.Errorf("state = %q", run.State)
	}
	if !ResumeRun(run) {
		t.Fatal("the run was not resumed")
	}
	if run.State != RunPending {
		t.Errorf("state = %q, want the state it had", run.State)
	}
}

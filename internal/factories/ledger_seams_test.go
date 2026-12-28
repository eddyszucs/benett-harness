package factories

import (
	"fmt"
	"testing"
	"time"
)

// Characterization of the ledger seams the audit flagged as
// untested: run filters, step numbering, closing satisfaction,
// compaction windows, suppression caps and once-consumption.

func seamRun(id string, stage Stage, state RunState, engaged bool, at time.Time) *Run {
	return &Run{
		Factory: RunFactory{
			ID: id, Scope: "code", Stage: stage,
			Steps: []StepInfo{
				{Number: 1, Text: "one"},
				{Number: 2, Text: "two"},
			},
			Closing: []ClosingStep{
				{Step: 6, ID: "tests", Verify: &Predicate{On: "shell.result"}},
				{Step: 7, ID: "shown", Attest: true},
			},
		},
		State:       state,
		Engaged:     engaged,
		ActivatedAt: at,
		Steps:       map[int]StepState{},
	}
}

func TestLedgerRunFilters(t *testing.T) {
	base := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	ledger := NewLedger("s1")
	active := seamRun("a", StageWork, RunActive, true, base)
	pending := seamRun("b", StageWork, RunPending, false, base.Add(time.Minute))
	paused := seamRun("c", StageWork, RunPaused, true, base.Add(2*time.Minute))
	closed := seamRun("d", StageWork, RunClosed, true, base.Add(3*time.Minute))
	for _, run := range []*Run{active, pending, paused, closed} {
		ledger.Runs[run.Factory.ID] = run
	}

	ids := func(runs []*Run) []string {
		var out []string
		for _, r := range runs {
			out = append(out, r.Factory.ID)
		}
		return out
	}
	if got := ids(ledger.ActiveRuns()); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("ActiveRuns = %v, want [a b]", got)
	}
	if got := ids(ledger.InjectedRuns()); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("InjectedRuns = %v, want [a b] (paused and closed carry nothing)", got)
	}
	if got := ids(ledger.EngagedRuns()); len(got) != 1 || got[0] != "a" {
		t.Errorf("EngagedRuns = %v, want [a] (paused engaged run excluded)", got)
	}
	if holder := ledger.ScopeHolder("code", ""); holder == nil {
		t.Error("ScopeHolder(code) = nil, want a live run")
	}
	// Ignoring a, the holder is another live (non-closed) run: b
	// (pending) or c (paused) — never a (ignored) or d (closed).
	holder := ledger.ScopeHolder("code", "a")
	if holder == nil {
		t.Fatal("ScopeHolder(code, ignore a) = nil, want another live run")
	}
	if holder.Factory.ID == "a" || holder.Factory.ID == "d" {
		t.Errorf("ScopeHolder(code, ignore a) = %s, want a live run other than a/d", holder.Factory.ID)
	}
	if holder := ledger.ScopeHolder("other-scope", ""); holder != nil {
		t.Errorf("ScopeHolder(other) = %s, want nil", holder.Factory.ID)
	}
}

func TestStepNumberingAndNextStep(t *testing.T) {
	run := seamRun("a", StageWork, RunActive, false, time.Now())
	if got := AllStepNumbers(run.Factory); len(got) != 4 || got[0] != 1 || got[3] != 7 {
		t.Errorf("AllStepNumbers = %v, want [1 2 6 7]", got)
	}
	if TotalStepCount(run) != 4 {
		t.Errorf("TotalStepCount = %d, want 4", TotalStepCount(run))
	}
	if !IsClosingStep(run, 6) || IsClosingStep(run, 1) {
		t.Error("IsClosingStep wrong for 6/1")
	}
	if step := NextStep(run); step == nil || step.Number != 1 {
		t.Errorf("NextStep(fresh) = %+v, want step 1", step)
	}
	if CurrentStepNumber(run) != 1 {
		t.Errorf("CurrentStepNumber(fresh) = %d, want 1", CurrentStepNumber(run))
	}
	run.Steps[1] = StepState{Status: StepDone, EvidenceKind: EvidenceAttested}
	run.Steps[2] = StepState{Status: StepSkipped, EvidenceKind: EvidenceSkipped}
	if step := NextStep(run); step == nil || step.Number != 6 || step.Text != "tests" {
		t.Errorf("NextStep(after work steps) = %+v, want closing step 6 with generated text", step)
	}
	run.Steps[6] = StepState{Status: StepDone, EvidenceKind: EvidenceObserved}
	run.Steps[7] = StepState{Status: StepAttested, EvidenceKind: EvidenceAttested}
	if step := NextStep(run); step != nil {
		t.Errorf("NextStep(all satisfied) = %+v, want nil", step)
	}
	if CurrentStepNumber(run) != 0 {
		t.Errorf("CurrentStepNumber(done) = %d, want 0", CurrentStepNumber(run))
	}
}

func TestClosingSatisfaction(t *testing.T) {
	run := seamRun("a", StageWork, RunActive, false, time.Now())
	verify := run.Factory.Closing[0]
	attest := run.Factory.Closing[1]

	// The model's word alone does not close a verify step.
	run.Steps[6] = StepState{Status: StepDone, EvidenceKind: EvidenceAttested}
	if ClosingStepSatisfied(run, verify) {
		t.Error("verify step satisfied by attested record, want open")
	}
	run.Steps[6] = StepState{Status: StepDone, EvidenceKind: EvidenceObserved}
	if !ClosingStepSatisfied(run, verify) {
		t.Error("verify step with observed evidence not satisfied")
	}
	// A skip closes either kind.
	run.Steps[7] = StepState{Status: StepSkipped, EvidenceKind: EvidenceSkipped}
	if !ClosingStepSatisfied(run, attest) {
		t.Error("skipped attest step not satisfied")
	}
	// Attest via the model's attested record.
	run.Steps[7] = StepState{Status: StepDone, EvidenceKind: EvidenceAttested}
	if !ClosingStepSatisfied(run, attest) {
		t.Error("attest step with attested done record not satisfied")
	}
	run.Steps[7] = StepState{Status: StepDone, EvidenceKind: EvidenceObserved}
	if ClosingStepSatisfied(run, attest) {
		t.Error("attest step satisfied by observed-only done, want open (attest takes the record)")
	}
	// Missing step state is open.
	delete(run.Steps, 6)
	if ClosingStepSatisfied(run, verify) {
		t.Error("verify step without state satisfied")
	}
	if open := ClosingOpen(run); len(open) != 2 {
		t.Errorf("ClosingOpen = %v, want both closing steps", open)
	}
	if missing := MissingClosing(run); len(missing) != 2 {
		t.Errorf("MissingClosing = %v, want both", missing)
	}
}

func TestLedgerCompactionWindows(t *testing.T) {
	ledger := NewLedger("s1")
	live := seamRun("a", StageWork, RunActive, false, time.Now())
	live.Injections = 2
	closed := seamRun("b", StageWork, RunClosed, false, time.Now())
	ledger.Runs["a"] = live
	ledger.Runs["b"] = closed

	ApplyCompaction(ledger)
	if live.FullUntil != 0 {
		t.Errorf("ApplyCompaction without pending set FullUntil=%d, want untouched 0", live.FullUntil)
	}
	MarkCompacted(ledger)
	if !ledger.CompactionPending {
		t.Fatal("MarkCompacted did not set pending")
	}
	ApplyCompaction(ledger)
	if ledger.CompactionPending {
		t.Error("ApplyCompaction left pending set")
	}
	if live.FullUntil != 5 {
		t.Errorf("live FullUntil = %d, want Injections(2)+3=5", live.FullUntil)
	}
	if live.LastFullStep == nil || *live.LastFullStep != 1 {
		t.Errorf("LastFullStep = %v, want current step 1", live.LastFullStep)
	}
	if closed.FullUntil != 0 {
		t.Errorf("closed run FullUntil = %d, want untouched", closed.FullUntil)
	}

	MarkEngaged(live, "intent")
	if !live.Engaged || live.EngagedBy != "intent" {
		t.Errorf("MarkEngaged = %+v", live)
	}
}

func TestIntentSuppressionCapAndDedup(t *testing.T) {
	ledger := NewLedger("s1")
	sup := IntentSuppression{FactoryID: "coding", Rule: "r1", Reason: "negated", Detail: "d"}
	RememberIntentSuppression(ledger, sup)
	RememberIntentSuppression(ledger, sup)
	if len(ledger.IntentSuppressions) != 1 {
		t.Fatalf("suppressions = %d, want deduped 1", len(ledger.IntentSuppressions))
	}
	for i := 0; i < 45; i++ {
		RememberIntentSuppression(ledger, IntentSuppression{
			FactoryID: "coding", Rule: fmt.Sprintf("r%d", i), Reason: "negated", Detail: "d",
		})
	}
	if len(ledger.IntentSuppressions) != 40 {
		t.Errorf("suppressions after cap = %d, want 40", len(ledger.IntentSuppressions))
	}
}

// TestIsSourceToolWiring pins the nil-SourceTool semantics the
// replay regression exposed: without a wired SourceTool only the
// foreign spellings classify; the engine and replay callers wire
// the declarations-derived SourceTool (see ReplayOptions).
func TestIsSourceToolWiring(t *testing.T) {
	bare := PredicateContext{ProjectRoot: "/repo"}
	if isSourceTool(bare, "write_file") {
		t.Error("nil SourceTool classified write_file, want false (foreign spellings only)")
	}
	if !isSourceTool(bare, "write") {
		t.Error("nil SourceTool did not classify the foreign spelling write")
	}
	wired := PredicateContext{ProjectRoot: "/repo", SourceTool: func(name string) bool {
		return name == "write_file"
	}}
	if !isSourceTool(wired, "write_file") {
		t.Error("wired SourceTool did not classify write_file")
	}
	if !isSourceTool(wired, "edit") {
		t.Error("wired SourceTool lost the foreign spelling edit")
	}
}

func TestConsumeOnceAndRemoveString(t *testing.T) {
	ledger := NewLedger("s1")
	if !ConsumeOnce(ledger, "coding", "p1") {
		t.Error("first ConsumeOnce = false, want true")
	}
	if ConsumeOnce(ledger, "coding", "p1") {
		t.Error("second ConsumeOnce = true, want false")
	}
	if !OnceConsumed(ledger, "coding", "p1") || OnceConsumed(ledger, "coding", "p2") {
		t.Error("OnceConsumed wrong")
	}
	if got := removeString([]string{"a", "b", "a", "c"}, "a"); len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Errorf("removeString = %v, want [b c]", got)
	}
	if got := removeString(nil, "a"); len(got) != 0 {
		t.Errorf("removeString(nil) = %v, want empty", got)
	}
}

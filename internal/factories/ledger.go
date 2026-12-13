package factories

import (
	"sort"
	"time"
)

// The ledger is the record of the factories of one session: one run per
// factory, its steps, its evidence, its reminders and its outcome, plus the
// order the runs were activated in and the triggers that could not be
// activated.
//
// It is the single source of /factory status, /factory why and the stop
// check. A second store would drift from it, and a status that disagrees
// with the reminder is worse than no status.

// NewLedger returns an empty ledger for a session.
func NewLedger(sessionID string) *Ledger {
	return &Ledger{
		SessionID: sessionID,
		Order:     []string{},
		Runs:      map[string]*Run{},
	}
}

// OrderedRuns returns the runs in injection order: by stage, then by
// activation, then by id.
//
// The order is computed from the ledger and not from the trigger that fired,
// so a ship factory activated before a work factory still renders after it,
// and every model call of a run sees the same order.
func (l *Ledger) OrderedRuns() []*Run {
	out := make([]*Run, 0, len(l.Runs))
	for _, run := range l.Runs {
		out = append(out, run)
	}
	sort.SliceStable(out, func(i, j int) bool {
		left, right := out[i], out[j]
		if leftRank, rightRank := StageRank(left.Factory.Stage), StageRank(right.Factory.Stage); leftRank != rightRank {
			return leftRank < rightRank
		}
		if !left.ActivatedAt.Equal(right.ActivatedAt) {
			return left.ActivatedAt.Before(right.ActivatedAt)
		}
		return left.Factory.ID < right.Factory.ID
	})
	return out
}

// ActiveRuns returns the runs that are active or about to be.
func (l *Ledger) ActiveRuns() []*Run {
	var out []*Run
	for _, run := range l.OrderedRuns() {
		if run.State == RunActive || run.State == RunPending {
			out = append(out, run)
		}
	}
	return out
}

// InjectedRuns returns the runs that a model call carries: a paused and a
// closed run carries nothing.
func (l *Ledger) InjectedRuns() []*Run {
	var out []*Run
	for _, run := range l.OrderedRuns() {
		if run.State != RunClosed && run.State != RunPaused {
			out = append(out, run)
		}
	}
	return out
}

// EngagedRuns returns the runs whose work has started.
func (l *Ledger) EngagedRuns() []*Run {
	var out []*Run
	for _, run := range l.OrderedRuns() {
		if run.State != RunClosed && run.Engaged && run.State != RunPaused {
			out = append(out, run)
		}
	}
	return out
}

// ScopeHolder returns the live run that holds a scope.
func (l *Ledger) ScopeHolder(scope, ignore string) *Run {
	for _, run := range l.Runs {
		if run.Factory.Scope == scope && run.State != RunClosed && run.Factory.ID != ignore {
			return run
		}
	}
	return nil
}

// AllStepNumbers returns the steps of a factory, in order.
func AllStepNumbers(factory RunFactory) []int {
	seen := map[int]bool{}
	var numbers []int
	for _, step := range factory.Steps {
		if seen[step.Number] {
			continue
		}
		seen[step.Number] = true
		numbers = append(numbers, step.Number)
	}
	for _, step := range factory.Closing {
		if seen[step.Step] {
			continue
		}
		seen[step.Step] = true
		numbers = append(numbers, step.Step)
	}
	sort.Ints(numbers)
	return numbers
}

// NextStep returns the first step of a run that is not done.
func NextStep(run *Run) *StepInfo {
	var ordered []StepInfo
	ordered = append(ordered, run.Factory.Steps...)
	for _, step := range run.Factory.Closing {
		text := step.Text
		if text == "" {
			text = step.ID
		}
		ordered = append(ordered, StepInfo{Number: step.Step, Text: text, Section: "closing"})
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Number < ordered[j].Number })

	for i := range ordered {
		step := ordered[i]
		if closing := closingStepOf(run.Factory, step.Number); closing != nil {
			if !ClosingStepSatisfied(run, *closing) {
				return &step
			}
			continue
		}
		state, ok := run.Steps[step.Number]
		if !ok || (state.Status != StepDone && state.Status != StepAttested && state.Status != StepSkipped) {
			return &step
		}
	}
	return nil
}

// CurrentStepNumber returns the number of the next open step, or 0.
func CurrentStepNumber(run *Run) int {
	if step := NextStep(run); step != nil {
		return step.Number
	}
	return 0
}

// TotalStepCount returns how many steps a factory has.
func TotalStepCount(run *Run) int {
	return len(AllStepNumbers(run.Factory))
}

// IsClosingStep reports whether a number is a closing step of a run.
func IsClosingStep(run *Run, step int) bool {
	return closingStepOf(run.Factory, step) != nil
}

// closingStepOf returns the closing step of a number.
func closingStepOf(factory RunFactory, step int) *ClosingStep {
	for i := range factory.Closing {
		if factory.Closing[i].Step == step {
			return &factory.Closing[i]
		}
	}
	return nil
}

// Activation describes one trigger that is about to activate a factory.
type Activation struct {
	Factory   *Factory
	Mode      TriggerMode
	Evidence  Evidence
	Engaged   bool
	EngagedBy string
	At        time.Time

	// Supersede closes a live run of the same scope first. Only an
	// explicit load does that: a trigger never takes a playbook away
	// from the job the user started.
	Supersede bool
}

// ActivationResult is what happened to an activation.
type ActivationResult struct {
	Run        *Run
	Superseded *Run
	Candidate  *Candidate

	// Reason is why the factory was not activated: the scope was taken,
	// or its run is closed and only an explicit load re-arms it.
	Reason string
}

// Activate marks a factory active in a session.
func Activate(ledger *Ledger, input Activation) ActivationResult {
	existing, hasExisting := ledger.Runs[input.Factory.ID]
	if hasExisting && existing.State == RunClosed {
		candidate := &Candidate{
			ID:       input.Factory.ID,
			Scope:    input.Factory.Scope,
			Mode:     input.Mode,
			Rule:     input.Evidence.Rule,
			Evidence: input.Evidence.Detail,
			At:       input.At,
		}
		if input.Mode != ModeExplicit {
			AddCandidate(ledger, candidate)
			return ActivationResult{Candidate: candidate, Reason: "closed-candidate"}
		}
		delete(ledger.Runs, input.Factory.ID)
		ledger.Order = removeString(ledger.Order, input.Factory.ID)
	}

	holder := ledger.ScopeHolder(input.Factory.Scope, input.Factory.ID)
	if holder != nil {
		if !input.Supersede {
			candidate := &Candidate{
				ID:       input.Factory.ID,
				Scope:    input.Factory.Scope,
				Mode:     input.Mode,
				Rule:     input.Evidence.Rule,
				Evidence: input.Evidence.Detail + "; the scope is held by " + holder.Factory.ID,
				At:       input.At,
			}
			AddCandidate(ledger, candidate)
			return ActivationResult{Candidate: candidate, Reason: "candidate-scope"}
		}
		CloseRun(holder, OutcomeSuperseded)
	}

	if existing, ok := ledger.Runs[input.Factory.ID]; ok && existing.State != RunClosed {
		existing.Mode = input.Mode
		existing.Evidence = input.Evidence
		existing.State = RunActive
		existing.Engaged = existing.Engaged || input.Engaged
		if existing.EngagedBy == "" {
			existing.EngagedBy = input.EngagedBy
		}
		if input.Mode == ModeExplicit {
			existing.Engaged = true
			existing.EngagedBy = "explicit load"
			existing.FullUntil = existing.Injections + 3
		}
		return ActivationResult{Run: existing}
	}

	steps := map[int]StepState{}
	for _, number := range AllStepNumbers(runFactoryOf(input.Factory)) {
		steps[number] = StepState{Status: StepOpen}
	}

	run := &Run{
		Factory:     runFactoryOf(input.Factory),
		Mode:        input.Mode,
		Evidence:    input.Evidence,
		State:       RunPending,
		Engaged:     input.Engaged,
		EngagedBy:   input.EngagedBy,
		Steps:       steps,
		ActivatedAt: input.At,
		FullUntil:   3,
	}
	ledger.Runs[run.Factory.ID] = run
	ledger.Order = append(ledger.Order, run.Factory.ID)

	result := ActivationResult{Run: run}
	if holder != nil {
		result.Superseded = holder
	}
	return result
}

// runFactoryOf takes the snapshot a run keeps for its lifetime.
func runFactoryOf(factory *Factory) RunFactory {
	return RunFactory{
		ID:          factory.ID,
		Layer:       factory.Layer,
		Name:        factory.Name,
		Description: factory.Description,
		Body:        factory.Body,
		Hash:        factory.Hash,
		Scope:       factory.Scope,
		Stage:       factory.Stage,
		Steps:       append([]StepInfo(nil), factory.Steps...),
		Closing:     append([]ClosingStep(nil), factory.Closing...),
		Engage:      append([]Predicate(nil), factory.Engage...),
		State:       append([]Predicate(nil), factory.State...),
	}
}

// AddCandidate records a trigger that could not be activated.
func AddCandidate(ledger *Ledger, candidate *Candidate) {
	for _, entry := range ledger.Candidates {
		if entry.ID == candidate.ID && entry.Scope == candidate.Scope &&
			entry.Rule == candidate.Rule && entry.Evidence == candidate.Evidence {
			return
		}
	}
	ledger.Candidates = append(ledger.Candidates, *candidate)
	if len(ledger.Candidates) > 50 {
		ledger.Candidates = ledger.Candidates[len(ledger.Candidates)-50:]
	}
}

// RememberIntentSuppression records a match that was suppressed.
func RememberIntentSuppression(ledger *Ledger, suppression IntentSuppression) {
	for _, entry := range ledger.IntentSuppressions {
		if entry.FactoryID == suppression.FactoryID && entry.Rule == suppression.Rule &&
			entry.Reason == suppression.Reason && entry.Detail == suppression.Detail {
			return
		}
	}
	ledger.IntentSuppressions = append(ledger.IntentSuppressions, suppression)
	if len(ledger.IntentSuppressions) > 40 {
		ledger.IntentSuppressions = ledger.IntentSuppressions[len(ledger.IntentSuppressions)-40:]
	}
}

// MarkEngaged records that the work of a run has started.
func MarkEngaged(run *Run, by string) {
	run.Engaged = true
	run.EngagedBy = by
}

// MarkInjected records that a model call carried the run.
func MarkInjected(run *Run) {
	run.State = RunActive
	run.Injections++
}

// ResetFullWindow gives a run the full body again for its next three
// injections.
func ResetFullWindow(run *Run) {
	run.FullUntil = run.Injections + 3
	step := CurrentStepNumber(run)
	run.LastFullStep = &step
}

// MarkCompacted records a compaction for the next injection.
func MarkCompacted(ledger *Ledger) {
	ledger.CompactionPending = true
}

// ApplyCompaction gives every live run the full body again.
//
// The summary replaced the messages that held the playbook, so the model
// carries the work but not the steps it was following.
func ApplyCompaction(ledger *Ledger) {
	if !ledger.CompactionPending {
		return
	}
	for _, run := range ledger.Runs {
		if run.State == RunClosed {
			continue
		}
		ResetFullWindow(run)
	}
	ledger.CompactionPending = false
}

// CloseRun closes a run with an outcome.
func CloseRun(run *Run, outcome Outcome) {
	run.State = RunClosed
	run.Outcome = outcome
	if outcome != OutcomeComplete {
		run.Engaged = false
	}
}

// PauseRun suspends a run without closing it.
func PauseRun(run *Run) bool {
	if run.State != RunActive && run.State != RunPending {
		return false
	}
	run.PausedFrom = run.State
	run.State = RunPaused
	return true
}

// ResumeRun restores a paused run.
func ResumeRun(run *Run) bool {
	if run.State != RunPaused {
		return false
	}
	run.State = run.PausedFrom
	if run.State == "" {
		run.State = RunActive
	}
	run.PausedFrom = ""
	return true
}

// RecordStep records the word of the model about a step.
//
// A done or attested record is an attestation, not a machine check: a
// verify step does not close on it, whatever the model says.
func RecordStep(run *Run, step int, status StepStatus, note string, at time.Time) bool {
	state, ok := run.Steps[step]
	if !ok {
		return false
	}
	state.Status = status
	state.At = at
	state.Evidence = note
	if status == StepBlocked {
		state.Reason = note
		state.EvidenceKind = ""
	} else {
		state.EvidenceKind = EvidenceAttested
	}
	run.Steps[step] = state
	return true
}

// SkipStep records a user decision that a step is not required.
func SkipStep(run *Run, step int, reason string, at time.Time) bool {
	state, ok := run.Steps[step]
	if !ok {
		return false
	}
	state.Status = StepSkipped
	state.EvidenceKind = EvidenceSkipped
	state.Reason = reason
	state.Evidence = reason
	state.At = at
	run.Steps[step] = state
	return true
}

// PromptKey identifies one admission of one prompt.
//
// The host may deliver the same admission twice; the key makes the second
// delivery a no-op instead of a second activation.
func PromptKey(sessionID, factoryID, messageID, text string) string {
	message := messageID
	if message == "" {
		message = contentHash(text)
	}
	return sessionID + "\x00" + factoryID + "\x00" + message
}

// RememberPromptKey records an admission and reports whether it is new.
func RememberPromptKey(ledger *Ledger, key string) bool {
	for _, existing := range ledger.PromptKeys {
		if existing == key {
			return false
		}
	}
	ledger.PromptKeys = append(ledger.PromptKeys, key)
	if len(ledger.PromptKeys) > 500 {
		ledger.PromptKeys = ledger.PromptKeys[len(ledger.PromptKeys)-500:]
	}
	return true
}

// ConsumeOnce records a predicate that may fire once and reports whether it
// may fire now.
func ConsumeOnce(ledger *Ledger, factoryID, predicateID string) bool {
	if ledger.OnceConsumed == nil {
		ledger.OnceConsumed = map[string][]string{}
	}
	for _, consumed := range ledger.OnceConsumed[factoryID] {
		if consumed == predicateID {
			return false
		}
	}
	ledger.OnceConsumed[factoryID] = append(ledger.OnceConsumed[factoryID], predicateID)
	return true
}

// OnceConsumed reports whether a predicate already fired.
func OnceConsumed(ledger *Ledger, factoryID, predicateID string) bool {
	for _, consumed := range ledger.OnceConsumed[factoryID] {
		if consumed == predicateID {
			return true
		}
	}
	return false
}

// StepIsSatisfied reports whether a step is done.
func StepIsSatisfied(run *Run, step int) bool {
	state, ok := run.Steps[step]
	if !ok {
		return false
	}
	return state.Status == StepDone || state.Status == StepAttested || state.Status == StepSkipped
}

// ClosingStepSatisfied reports whether a closing step closes the run.
//
// A user skip closes it, a verify step needs observed evidence, and an
// attest step takes the record of the model. The word of the model is not
// a substitute for the machine check: a verify step that the model marked
// done stays open until the evidence arrives.
func ClosingStepSatisfied(run *Run, step ClosingStep) bool {
	state, ok := run.Steps[step.Step]
	if !ok {
		return false
	}
	if state.Status == StepSkipped {
		return true
	}
	if step.Verify != nil {
		return state.Status == StepDone && state.EvidenceKind == EvidenceObserved
	}
	if step.Attest {
		return state.Status == StepAttested ||
			(state.Status == StepDone && state.EvidenceKind == EvidenceAttested)
	}
	return false
}

// ClosingOpen returns the closing steps that are still open.
func ClosingOpen(run *Run) []ClosingStep {
	var open []ClosingStep
	for _, step := range run.Factory.Closing {
		if !ClosingStepSatisfied(run, step) {
			open = append(open, step)
		}
	}
	return open
}

// MissingClosing is ClosingOpen under the name the reports use.
func MissingClosing(run *Run) []ClosingStep {
	return ClosingOpen(run)
}

// removeString returns a list without a value.
func removeString(list []string, value string) []string {
	out := make([]string, 0, len(list))
	for _, entry := range list {
		if entry != value {
			out = append(out, entry)
		}
	}
	return out
}

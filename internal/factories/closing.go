package factories

import (
	"strings"
	"time"
)

// This file is the stop check: at the end of a turn, every engaged factory
// is asked whether its closing steps happened, and the answer is evidence
// and not an opinion.
//
// A step with a verify predicate closes only when the session observed
// something that matches it. A step with attest closes on the word of the
// model, which is the weaker evidence and is reported as such. A step the
// user skipped is closed by the user's decision and not by the work.
//
// A run that is not done gets one reminder, combined with the other runs of
// the same check. After the reminder limit it closes as incomplete, and the
// report says which step was never proven.

// TimedObserved is an observation with the moment it was made.
type TimedObserved struct {
	At    time.Time
	Event Observed
}

// ClosingEvaluation is the answer for one run.
type ClosingEvaluation struct {
	Run *Run

	// Missing are the closing steps that are still open.
	Missing []MissingStep
}

// MissingStep is one closing step that did not close.
type MissingStep struct {
	Step int
	ID   string
	Text string
	Kind string
}

// StopCheckResult is the answer for a whole session.
type StopCheckResult struct {
	Complete   []*Run
	Missing    []ClosingEvaluation
	Incomplete []*Run
	Reminded   []*Run
}

// EvaluateRun checks the closing steps of a run against the observations of
// the session.
//
// A verify step that matches is closed in the ledger, so the next check does
// not look for it again, and /factory status shows what closed it.
func EvaluateRun(run *Run, events []TimedObserved, ctx PredicateContext, at time.Time) ClosingEvaluation {
	var missing []MissingStep

	for _, step := range run.Factory.Closing {
		if ClosingStepSatisfied(run, step) {
			continue
		}

		if step.Verify != nil {
			if detail, found := checkVerify(*step.Verify, events, ctx); found {
				state := run.Steps[step.Step]
				state.Status = StepDone
				state.EvidenceKind = EvidenceObserved
				state.Evidence = detail
				state.At = at
				run.Steps[step.Step] = state
				continue
			}
			missing = append(missing, MissingStep{Step: step.Step, ID: step.ID, Text: step.Text, Kind: "verify"})
			continue
		}

		if step.Attest {
			missing = append(missing, MissingStep{Step: step.Step, ID: step.ID, Text: step.Text, Kind: "attest"})
			continue
		}

		missing = append(missing, MissingStep{Step: step.Step, ID: step.ID, Text: step.Text, Kind: "verify"})
	}

	return ClosingEvaluation{Run: run, Missing: missing}
}

// checkVerify looks for one observation that satisfies a predicate.
func checkVerify(predicate Predicate, events []TimedObserved, ctx PredicateContext) (string, bool) {
	for _, entry := range events {
		switch entry.Event.Kind {
		case KindPrompt, KindTurn, KindFactory:
			continue
		}
		if match, ok := EvaluatePredicate(predicate, entry.Event, ctx); ok {
			return match.Detail, true
		}
	}
	return "", false
}

// ReminderText renders the one reminder a stop check sends.
//
// One reminder lists every factory and every open step: a reminder per
// factory would be a pile of turns about the same moment.
func ReminderText(evaluations []ClosingEvaluation, maxReminders int) string {
	lines := []string{
		"Factories stop check: one or more closing steps are still open for this turn.",
		"Finish them, or record them with the factory_step tool. A step with no machine check must be recorded as attested.",
	}
	for _, evaluation := range evaluations {
		steps := make([]string, 0, len(evaluation.Missing))
		for _, step := range evaluation.Missing {
			label := itoa(step.Step) + " " + step.ID
			if step.Kind == "attest" {
				label += " (attest)"
			}
			steps = append(steps, label)
		}
		lines = append(lines, "- "+evaluation.Run.Factory.ID+": "+strings.Join(steps, "; ")+
			" (reminder "+itoa(evaluation.Run.Reminders)+" of at most "+itoa(maxReminders)+")")
	}
	lines = append(lines,
		"If a step is not required, the user can run /factory skip <factory> <step> --reason <text>. "+
			"The run closes as incomplete after the reminder limit.")
	return strings.Join(lines, "\n")
}

// StopCheckOptions configures a stop check.
type StopCheckOptions struct {
	// MaxReminders is the limit of one run. Zero means
	// DefaultMaxReminders.
	MaxReminders int

	// Context is what a closing predicate is evaluated against.
	Context PredicateContext

	// At is the moment of the check.
	At time.Time
}

// StopCheck evaluates the engaged runs of a session.
//
// A complete run closes as complete, a run at its reminder limit closes as
// incomplete, and the rest produce one combined reminder. A run that is not
// engaged is left alone: a playbook loaded for a job that has not started
// has nothing to prove yet.
func StopCheck(ledger *Ledger, events []TimedObserved, options StopCheckOptions) StopCheckResult {
	maxReminders := options.MaxReminders
	if maxReminders <= 0 {
		maxReminders = DefaultMaxReminders
	}

	result := StopCheckResult{}

	for _, run := range ledger.EngagedRuns() {
		relevant := make([]TimedObserved, 0, len(events))
		for _, entry := range events {
			if entry.At.Before(run.ActivatedAt) {
				continue
			}
			relevant = append(relevant, entry)
		}

		evaluation := EvaluateRun(run, relevant, options.Context, options.At)
		if len(evaluation.Missing) == 0 {
			CloseRun(run, OutcomeComplete)
			result.Complete = append(result.Complete, run)
			continue
		}
		if run.Reminders >= maxReminders {
			CloseRun(run, OutcomeIncomplete)
			result.Incomplete = append(result.Incomplete, run)
			continue
		}
		result.Missing = append(result.Missing, evaluation)
	}

	for i := range result.Missing {
		run := result.Missing[i].Run
		run.Reminders++
		result.Reminded = append(result.Reminded, run)
	}

	return result
}

// ReportComplete renders what closed as complete.
func ReportComplete(runs []*Run) string {
	lines := []string{"Factories closed these runs as complete:"}
	for _, run := range runs {
		steps := make([]string, 0, len(run.Factory.Closing))
		for _, step := range run.Factory.Closing {
			kind := "unrecorded"
			if state, ok := run.Steps[step.Step]; ok && state.EvidenceKind != "" {
				kind = string(state.EvidenceKind)
			}
			steps = append(steps, itoa(step.Step)+" "+step.ID+" ("+kind+")")
		}
		lines = append(lines, "- "+run.Factory.ID+": "+strings.Join(steps, "; "))
	}
	lines = append(lines, "An attested step is the model's own record, not a machine check.")
	return strings.Join(lines, "\n")
}

// ReportIncomplete renders what closed without its closing steps.
func ReportIncomplete(runs []*Run) string {
	lines := []string{"Factories closed these runs as incomplete; the closing steps were not satisfied:"}
	for _, run := range runs {
		open := MissingClosing(run)
		parts := make([]string, 0, len(open))
		for _, step := range open {
			parts = append(parts, itoa(step.Step)+" "+step.ID)
		}
		joined := strings.Join(parts, ", ")
		if joined == "" {
			joined = "no closing step recorded"
		}
		lines = append(lines, "- "+run.Factory.ID+": "+joined)
	}
	lines = append(lines, "The playbook is still available with /factory <id> if the job resumes.")
	return strings.Join(lines, "\n")
}

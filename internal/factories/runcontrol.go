package factories

import (
	"fmt"
	"strings"
	"time"
)

// Step records the progress of the model on a step.
func (e *Engine) Step(factoryID string, step int, status StepStatus, note string) (string, error) {
	if e == nil {
		return "", fmt.Errorf("the session has no factory")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stepLocked(factoryID, step, status, note)
}

// stepLocked records the progress of the model on a step.
func (e *Engine) stepLocked(factoryID string, step int, status StepStatus, note string) (string, error) {
	run, err := e.resolveRun(factoryID, true)
	if err != nil {
		return "", err
	}
	if step < 1 {
		return "", fmt.Errorf("step must be a positive integer")
	}
	if _, ok := run.Steps[step]; !ok {
		return "", fmt.Errorf("step %d does not exist for %s. Steps: %s", step, run.Factory.ID, stepNumbers(run))
	}
	if status != StepDone && status != StepAttested && status != StepBlocked {
		return "", fmt.Errorf("status must be done, attested or blocked")
	}

	at := e.now()
	RecordStep(run, step, status, note, at)
	if status != StepBlocked {
		MarkEngaged(run, "factory_step "+itoa(step)+" ("+string(status)+")")
	}
	run.FullUntil = run.Injections + 3
	e.trace.Add(Observed{Kind: KindFactory, At: at, FactoryID: run.Factory.ID, Action: string(status), Detail: "step " + itoa(step)})
	e.persist()

	suffix := ""
	if closing := closingStepOf(run.Factory, step); closing != nil {
		if closing.Verify != nil {
			suffix = " Closing step " + closing.ID + " still needs its machine check to be satisfied."
		} else {
			suffix = " Closing step " + closing.ID + " is now recorded as attested."
		}
	}

	if status == StepBlocked {
		message := "Recorded a conflict at step " + itoa(step) + " for " + run.Factory.ID + "."
		if note != "" {
			message += " Note: " + note
		}
		return message + suffix, nil
	}

	message := "Recorded step " + itoa(step) + " for " + run.Factory.ID + " as " + string(status) + "."
	if note != "" {
		message += " Note: " + note
	}
	return message + suffix, nil
}

// Show returns the whole playbook of a run and forces a full injection of
// it on the next model call.
func (e *Engine) Show(factoryID string) (string, error) {
	if e == nil {
		return "", fmt.Errorf("the session has no factory")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.showLocked(factoryID)
}

// showLocked is Show without the lock.
func (e *Engine) showLocked(factoryID string) (string, error) {
	run, err := e.resolveRun(factoryID, true)
	if err != nil {
		return "", err
	}
	e.forceFull[run.Factory.ID] = true
	e.persist()

	var closing []string
	for _, entry := range run.Factory.Closing {
		kind := "(attest)"
		if entry.Verify != nil {
			kind = "(verified)"
		}
		closing = append(closing, "- "+itoa(entry.Step)+" "+entry.ID+" "+kind)
	}
	return run.Factory.Body + "\n\n## Closing step checks\n" + strings.Join(closing, "\n") +
		"\n\nThe full playbook will be injected again on the next model call.", nil
}

// Brief returns what a delegation brief must carry.
//
// A subagent never receives the playbook: the parent carries the steps into
// the brief, and the engine mirrors the work of the child as evidence for
// the parent's closing checks.
func (e *Engine) Brief(factoryID string) (string, error) {
	if e == nil {
		return "", fmt.Errorf("the session has no factory")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.briefLocked(factoryID)
}

// briefLocked is Brief without the lock.
func (e *Engine) briefLocked(factoryID string) (string, error) {
	run, err := e.resolveRun(factoryID, true)
	if err != nil {
		return "", err
	}

	steps := make([]string, 0, len(run.Factory.Steps))
	for _, step := range run.Factory.Steps {
		steps = append(steps, itoa(step.Number)+". "+step.Text)
	}
	closing := make([]string, 0, len(run.Factory.Closing))
	for _, step := range run.Factory.Closing {
		check := "attested by the parent after the subagent reports"
		if step.Verify != nil {
			check = "verify " + DescribePredicate(*step.Verify)
		}
		line := itoa(step.Step) + ". " + step.ID + " — " + check
		if step.Text != "" {
			line += " (" + step.Text + ")"
		}
		closing = append(closing, line)
	}

	return strings.Join([]string{
		"Delegation brief for " + run.Factory.ID + " (scope " + run.Factory.Scope + ", stage " + string(run.Factory.Stage) + ").",
		"A subagent does not receive this playbook. Put these steps in its brief and require it to report what it ran",
		"and what it observed, especially for each closing step.",
		"",
		"Steps:",
		strings.Join(steps, "\n"),
		"",
		"Closing steps:",
		strings.Join(closing, "\n"),
		"",
		"The harness records tool, shell and result events from delegated child sessions as evidence for the parent's",
		"closing checks. It does not inject the playbook into the child, so the brief above is the only carrier.",
	}, "\n"), nil
}

// resolveRun returns the run of an id.
//
// Without an id, the only live run answers; with more than one, the call is
// refused with the list of ids instead of a guess, because the wrong guess
// records progress on the wrong playbook.
func (e *Engine) resolveRun(id string, liveOnly bool) (*Run, error) {
	if id != "" {
		run, ok := e.ledger.Runs[id]
		if !ok {
			return nil, fmt.Errorf("no factory %q is active in this session. Active: %s", id, e.activeIDs())
		}
		if liveOnly && run.State == RunClosed {
			return nil, fmt.Errorf("the factory %q is closed (%s)", id, run.Outcome)
		}
		return run, nil
	}

	live := e.ledger.InjectedRuns()
	var active []*Run
	for _, run := range live {
		if run.State == RunActive || run.State == RunPending {
			active = append(active, run)
		}
	}
	switch len(active) {
	case 0:
		return nil, fmt.Errorf("no factory is active in this session. Run /factory <id> first")
	case 1:
		return active[0], nil
	default:
		ids := make([]string, 0, len(active))
		for _, run := range active {
			ids = append(ids, run.Factory.ID)
		}
		return nil, fmt.Errorf("more than one factory is active (%s); pass the factory id", strings.Join(ids, ", "))
	}
}

// activeIDs renders the ids of the session for a message.
func (e *Engine) activeIDs() string {
	var ids []string
	for _, run := range e.ledger.OrderedRuns() {
		if run.State != RunClosed {
			ids = append(ids, run.Factory.ID)
		}
	}
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// stepNumbers renders the steps of a run for a message.
func stepNumbers(run *Run) string {
	numbers := AllStepNumbers(run.Factory)
	parts := make([]string, 0, len(numbers))
	for _, number := range numbers {
		parts = append(parts, itoa(number))
	}
	return strings.Join(parts, ", ")
}

// logDecision reports a trigger decision.
func (e *Engine) logDecision(factoryID, decision, detail string) {
	e.opts.Log("debug", "factory decision: "+decision+" "+factoryID+": "+detail)
}

// now returns the moment of the engine.
func (e *Engine) now() time.Time {
	return e.opts.Now()
}

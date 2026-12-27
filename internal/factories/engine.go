package factories

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// The engine is the seam between the harness and the factories.
//
// It owns the registry, the ledger, the trace and the trust store of one
// session, and it is called by the agent loop at the moments that matter:
//
//	admission      the text of the prompt, for the intent rules
//	every call     the block that the request carries
//	every tool     the observation a state rule reads
//	turn end       the stop check, and its one reminder
//
// The engine is one goroutine's object: the loop calls it around its own
// work. The subagent runner calls it from the goroutine of a child, so the
// state is guarded, but nothing here starts a goroutine of its own.

// Engine holds the factories of one session.
type Engine struct {
	mu sync.Mutex

	opts     Options
	registry *Registry
	store    *Store

	ledger   *Ledger
	evidence []TimedObserved
	trace    *TraceStore

	trust      map[string]map[string]string
	projectKey string

	forceFull map[string]bool
	lastVCS   *VCSState
	lastVCSAt time.Time

	warnings []error
	closed   bool

	// mining is the trace of the last /factory mine, kept so
	// /factory check can replay the draft against it.
	mining *miningState
}

// miningState is the trace a mined draft is replayed against.
type miningState struct {
	trace        []TraceEvent
	activeScopes []string
}

// New returns the engine of a session.
//
// A nil engine is a session without factories: the feature is switched off,
// or no library exists and no factory was ever asked for. The compiler
// makes the caller handle that, and the loop treats it as "nothing to do".
func New(opts Options) (*Engine, error) {
	if opts.Disabled {
		return nil, nil
	}
	if !opts.TrustedProject {
		// A project factory is read only from a project the user
		// trusted. The composition root already leaves the directory
		// empty; the engine enforces it too, so no caller can load the
		// factories of a repository by accident.
		opts.ProjectDir = ""
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Log == nil {
		opts.Log = func(level, message string) {}
	}

	engine := &Engine{
		opts:       opts,
		store:      NewStore(opts.StateDir),
		trace:      NewTraceStore(opts.MaxTraceEvents, opts.Redact),
		forceFull:  map[string]bool{},
		projectKey: workspace.DirectoryKey(opts.WorkDir),
		trust:      map[string]map[string]string{},
	}
	engine.store.SetRedact(opts.Redact)

	if opts.StateDir != "" {
		trust, err := engine.store.LoadTrust()
		if err != nil {
			engine.warnings = append(engine.warnings, err)
		} else {
			engine.trust = trust
		}
	}

	// The approvals reach the registry before it decides what a project
	// factory is worth: an approved factory is usable and an unapproved
	// one is not, and the loader is where the difference is made.
	if err := engine.reloadRegistry(); err != nil {
		return nil, err
	}
	engine.warnings = append(engine.warnings, engine.registry.Warnings()...)

	if opts.SessionID != "" && opts.StateDir != "" {
		ledger, ok, err := engine.store.LoadLedger(opts.SessionID)
		if err != nil {
			engine.warnings = append(engine.warnings, err)
		} else if ok {
			engine.ledger = ledger
		}
	}
	if engine.ledger == nil {
		engine.ledger = NewLedger(opts.SessionID)
	}

	return engine, nil
}

// reloadRegistry reads the libraries again with the current approvals.
func (e *Engine) reloadRegistry() error {
	registry, err := LoadRegistry(RegistryOptions{
		ProjectRoot:   e.opts.WorkDir,
		ProjectDir:    e.opts.ProjectDir,
		GlobalDir:     e.opts.GlobalDir,
		Approvals:     e.approvals(),
		KnownSkillIDs: e.opts.KnownSkillIDs,
		Log:           e.opts.Log,
	})
	if err != nil {
		return err
	}
	e.registry = registry
	return nil
}

// Enabled reports whether the session has a factory engine.
func (e *Engine) Enabled() bool {
	return e != nil
}

// Warnings returns the problems found while the libraries were read.
func (e *Engine) Warnings() []error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]error(nil), e.warnings...)
}

// Registry returns the factories of the session.
func (e *Engine) Registry() *Registry {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.registry
}

// Factories returns the factories of the session, sorted by id.
func (e *Engine) Factories() []*Factory {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.registry.All()
}

// HasActive reports whether a factory is live in the session.
//
// The tools of the model are offered only when one is: a tool that says
// "no factory is active" is a tool the model wastes a call on.
func (e *Engine) HasActive() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.ledger.InjectedRuns()) > 0
}

// HandlePrompt runs the intent matcher over a prompt.
//
// The prompt of a factory command is not matched: the user asked for a
// factory by name, and matching it again would load a second playbook for
// the same job.
func (e *Engine) HandlePrompt(text, origin string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	at := e.now()
	e.recordEvidence(Observed{Kind: KindPrompt, At: at, Text: text, Origin: origin})
	e.trace.Add(Observed{Kind: KindPrompt, At: at, Text: text, Origin: origin})

	if origin != "" && origin != "user" {
		return
	}

	for _, factory := range e.registry.Matchable() {
		if len(factory.Intent) == 0 {
			continue
		}
		if run, ok := e.ledger.Runs[factory.ID]; ok && run.State != RunClosed {
			continue
		}

		explanation := ExplainIntent(factory.Intent, text)
		if explanation.Match == nil {
			for _, suppression := range explanation.Suppressions {
				RememberIntentSuppression(e.ledger, IntentSuppression{
					FactoryID: factory.ID,
					Rule:      suppression.Rule,
					Reason:    suppression.Reason,
					Detail:    suppression.Detail,
					At:        at,
				})
			}
			if len(explanation.Suppressions) > 0 {
				e.logDecision(factory.ID, "skip", "the intent match was suppressed")
			}
			continue
		}

		key := PromptKey(e.ledger.SessionID, factory.ID, "", text)
		if !RememberPromptKey(e.ledger, key) {
			continue
		}

		e.activate(factory, ModeIntent, Evidence{
			Rule:   explanation.Match.Rule,
			Detail: explanation.Match.Detail,
			At:     at,
			Mode:   ModeIntent,
		}, false)
	}

	e.persist()
}

// Injection renders the block the next model call carries.
//
// It is called before every call and not once per run: a state trigger that
// fired in the middle of the turn has to reach the request that follows it,
// and the digest window is computed from the calls that were made.
func (e *Engine) Injection() (string, bool) {
	if e == nil {
		return "", false
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	ApplyCompaction(e.ledger)

	runs := e.ledger.InjectedRuns()
	if len(runs) == 0 {
		return "", false
	}

	result := RenderInjection(runs, RenderOptions{
		MaxTokens: e.opts.MaxBlockTokens,
		ForceFull: e.forceFull,
	})
	for _, entry := range result.Entries {
		MarkInjected(entry.Run)
	}

	modes := make([]InjectedMode, 0, len(result.Entries))
	for _, entry := range result.Entries {
		modes = append(modes, InjectedMode{ID: entry.Run.Factory.ID, Mode: string(entry.Mode)})
	}
	e.ledger.LastInjection = &LastInjection{
		Tokens:   result.Tokens,
		Modes:    modes,
		Degraded: result.Degraded,
		At:       e.now(),
	}
	e.forceFull = map[string]bool{}

	e.persist()
	return result.Text, true
}

// MarkCompacted tells the engine that the head of the conversation was
// summarized.
//
// The playbook was part of the messages that were replaced, so every live
// run gets its body again on the next call.
func (e *Engine) MarkCompacted() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	MarkCompacted(e.ledger)
	e.persist()
}

// TurnStart opens a turn.
func (e *Engine) TurnStart() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ledger.Turn++
	e.ledger.Interrupted = false
	e.recordEvidence(Observed{Kind: KindTurn, At: e.now(), TurnPhase: "start"})
	e.persist()
}

// TurnInterrupted marks the turn as stopped by the user or by an error.
//
// A stop check after an interrupted turn would nag about a job the user
// stopped, so the engine remembers it and the next check is skipped.
func (e *Engine) TurnInterrupted() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ledger.Interrupted = true
	e.persist()
}

// TurnEnd runs the stop check and returns the one reminder it wants to
// send.
//
// The reminder is a user message of the session: the model has not
// finished, and the loop continues the turn with it. A run that is closed
// as complete or as incomplete is reported through the log; the caller
// shows it to the user.
func (e *Engine) TurnEnd() (string, bool) {
	if e == nil {
		return "", false
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	at := e.now()
	e.recordEvidence(Observed{Kind: KindTurn, At: at, TurnPhase: "end"})
	e.trace.Add(Observed{Kind: KindTurn, At: at, TurnPhase: "end"})

	if e.ledger.Interrupted {
		e.ledger.Interrupted = false
		e.persist()
		return "", false
	}

	engaged := e.ledger.EngagedRuns()
	if len(engaged) == 0 {
		e.persist()
		return "", false
	}

	vcs := e.sampleVCS()
	events := e.evidence

	result := StopCheck(e.ledger, events, StopCheckOptions{
		MaxReminders: e.opts.MaxReminders,
		Context:      PredicateContext{ProjectRoot: e.opts.WorkDir, Config: e.registry.Config(), VCS: vcs, SourceTool: e.opts.SourceTool},
		At:           at,
	})

	for _, run := range result.Complete {
		e.logDecision(run.Factory.ID, "close", "complete")
	}
	if len(result.Complete) > 0 {
		e.opts.Log("info", ReportComplete(result.Complete))
	}
	if len(result.Incomplete) > 0 {
		e.opts.Log("warn", ReportIncomplete(result.Incomplete))
	}

	if len(result.Missing) == 0 {
		e.persist()
		return "", false
	}

	text := ReminderText(result.Missing, e.maxReminders())
	e.persist()
	return text, true
}

// maxReminders returns the reminder limit of the session.
func (e *Engine) maxReminders() int {
	if e.opts.MaxReminders > 0 {
		return e.opts.MaxReminders
	}
	return DefaultMaxReminders
}

// Observe records an event of the agent loop and lets the triggers read it.
//
// The event is what the session did: a tool that about to run or that ran,
// a shell command and its result, the state of the working tree. The
// trigger engine decides whether the event starts a job.
func (e *Engine) Observe(event Observed) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	if event.At.IsZero() {
		event.At = e.now()
	}
	e.normalize(&event)
	e.recordEvidence(event)
	e.trace.Add(event)

	observations := []Observed{event}
	if event.Kind == KindTool || event.Kind == KindShell {
		if vcs := e.sampleVCS(); vcs != nil {
			vcsEvent := Observed{Kind: KindVCS, At: e.now(), Dirty: vcs.Dirty, Branch: vcs.Branch}
			e.recordEvidence(vcsEvent)
			e.trace.Add(vcsEvent)
			observations = append(observations, vcsEvent)
		}
	}

	e.processObservations(observations)
	e.persist()
}

// ObserveDelegated records the event of a subagent as evidence of the
// parent.
//
// A child is never injected and never triggers: the playbook is the
// parent's, and the parent decides. What the child does still counts as
// evidence for the closing checks, so a verify step can be satisfied by the
// work of a subagent.
func (e *Engine) ObserveDelegated(event Observed) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	if event.At.IsZero() {
		event.At = e.now()
	}
	event.Delegated = true
	e.normalize(&event)
	e.recordEvidence(event)
	e.persist()
}

// normalize turns the raw arguments of a tool call into the paths a trigger
// reads, and releases the arguments.
//
// A write tool carries the whole file in its arguments, and the evidence of
// a session lives in memory until the session ends. The paths are computed
// once, with the working directory of the session, and the arguments are
// dropped: the trigger never reads the content of a file, and the content
// of a file is the largest thing a tool call carries.
func (e *Engine) normalize(event *Observed) {
	if event.Kind != KindTool {
		return
	}
	if len(event.Paths) == 0 {
		event.Paths = PathsFor(*event, e.opts.WorkDir)
	}
	event.Input = nil
}

// processObservations runs the state triggers and the engagement rules.
func (e *Engine) processObservations(observations []Observed) {
	if len(observations) == 0 {
		return
	}

	vcs := e.lastVCS
	ctx := PredicateContext{ProjectRoot: e.opts.WorkDir, Config: e.registry.Config(), VCS: vcs, SourceTool: e.opts.SourceTool}

	for _, factory := range e.registry.Matchable() {
		if len(factory.State) == 0 {
			continue
		}
		run, live := e.ledger.Runs[factory.ID]
		if live && run.State != RunClosed {
			continue
		}

		for index, predicate := range factory.State {
			var matched *PredicateMatch
			// The moment of the observation that fired the trigger is
			// the moment the run starts. Taking the clock again here
			// would put the start a few nanoseconds after the event,
			// and the stop check drops the evidence of an event that
			// happened before the run: the event that started the job
			// would stop being evidence for its own closing step.
			matchedAt := e.now()
			for i := range observations {
				if match, ok := EvaluatePredicate(predicate, observations[i], ctx); ok {
					matched = &match
					matchedAt = observations[i].At
					break
				}
			}
			if matched == nil {
				continue
			}

			once := predicate.Once
			if once == "" {
				once = "session"
			}
			key := predicateRule(predicate, predicate.On+":"+itoa(index))
			if once == "turn" {
				key += "@turn" + itoa(e.ledger.Turn)
			}
			if once != "always" && OnceConsumed(e.ledger, factory.ID, key) {
				continue
			}
			if once != "always" {
				ConsumeOnce(e.ledger, factory.ID, key)
			}

			at := matchedAt
			if run != nil && run.State == RunClosed {
				AddCandidate(e.ledger, &Candidate{
					ID:       factory.ID,
					Scope:    factory.Scope,
					Mode:     ModeState,
					Rule:     matched.Rule,
					Evidence: matched.Detail + "; the run is closed",
					At:       at,
				})
				e.logDecision(factory.ID, "candidate", "the run is closed")
				break
			}

			e.activate(factory, ModeState, Evidence{
				Rule:   matched.Rule,
				Detail: matched.Detail,
				At:     at,
				Mode:   ModeState,
			}, false)
			break
		}
	}

	for _, run := range e.ledger.Runs {
		if run.State == RunClosed || run.State == RunPaused || run.Engaged {
			continue
		}
		for _, event := range observations {
			if match, ok := EvaluateAny(run.Factory.Engage, event, ctx); ok {
				MarkEngaged(run, match.Detail)
				e.logDecision(run.Factory.ID, "engage", match.Detail)
				break
			}
		}
	}
}

// activate starts a run and reports the decision.
func (e *Engine) activate(factory *Factory, mode TriggerMode, evidence Evidence, supersede bool) {
	engaged := mode == ModeExplicit || (len(factory.Engage) == 0 && len(factory.State) == 0)

	result := Activate(e.ledger, Activation{
		Factory:   factory,
		Mode:      mode,
		Evidence:  evidence,
		Engaged:   engaged,
		At:        evidence.At,
		Supersede: supersede,
	})

	if result.Superseded != nil {
		e.logDecision(result.Superseded.Factory.ID, "close", "superseded")
		e.trace.Add(Observed{Kind: KindFactory, At: evidence.At, FactoryID: result.Superseded.Factory.ID, Action: "closed", Detail: "superseded"})
	}
	if result.Candidate != nil {
		e.logDecision(factory.ID, "candidate", result.Reason+": "+result.Candidate.Evidence)
		return
	}
	if result.Run == nil {
		return
	}

	if mode == ModeExplicit {
		MarkEngaged(result.Run, "explicit load")
	}
	e.logDecision(factory.ID, "inject", string(mode)+": "+evidence.Detail)
	e.trace.Add(Observed{Kind: KindFactory, At: evidence.At, FactoryID: factory.ID, Action: "activated", Detail: string(mode) + ": " + evidence.Detail})
}

// recordEvidence keeps an observation for the closing checks.
func (e *Engine) recordEvidence(event Observed) {
	entry := TimedObserved{At: event.At, Event: event}
	if entry.At.IsZero() {
		entry.At = e.now()
	}
	e.evidence = append(e.evidence, entry)
	if len(e.evidence) > 1500 {
		e.evidence = e.evidence[len(e.evidence)-1500:]
	}
}

// sampleVCS reads the state of the working tree.
//
// The state is sampled when the event says something happened and only when
// a factory actually asks about it: a git process per tool call would cost
// more than every trigger of the session. A sample is reused for a second,
// so a burst of calls does not spawn a burst of processes.
func (e *Engine) sampleVCS() *VCSState {
	if e.opts.VCSSampler == nil || !e.wantsVCS() {
		return e.lastVCS
	}
	now := e.now()
	if e.lastVCS != nil && now.Sub(e.lastVCSAt) < time.Second {
		return e.lastVCS
	}
	e.lastVCSAt = now
	state, err := e.opts.VCSSampler()
	if err != nil {
		e.opts.Log("debug", "cannot read the state of the working tree: "+err.Error())
		return e.lastVCS
	}
	if state != nil {
		e.lastVCS = state
	}
	return e.lastVCS
}

// wantsVCS reports whether a factory asks about the working tree.
func (e *Engine) wantsVCS() bool {
	for _, factory := range e.registry.All() {
		for _, predicate := range append(append([]Predicate{}, factory.State...), factory.Engage...) {
			if predicate.On == "vcs" {
				return true
			}
			for _, requirement := range predicate.Require {
				if requirement.VCS != nil {
					return true
				}
			}
		}
		for _, step := range factory.Closing {
			if step.Verify != nil && step.Verify.On == "vcs" {
				return true
			}
		}
	}
	return false
}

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

// persist writes the ledger when the session has a store.
//
// A session that cannot write its ledger is still a session: the failure is
// a warning, not a stopped run, because the state lives in memory and the
// model did nothing wrong.
func (e *Engine) persist() {
	if e.opts.StateDir == "" || e.ledger == nil {
		return
	}
	if err := e.store.SaveLedger(e.ledger); err != nil {
		e.warnings = append(e.warnings, err)
	}
}

// approvals returns the approvals of this project.
func (e *Engine) approvals() map[string]string {
	if e.trust == nil {
		return map[string]string{}
	}
	return e.trust[e.projectKey]
}

// closeSession marks the engine closed.
//
// The ledger is written one last time: a session that ends keeps the record
// of the factories it ran, which is what /factory report reads.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.opts.StateDir == "" {
		return nil
	}
	return e.store.SaveLedger(e.ledger)
}

// ExportTrace writes the trace of the session as JSONL.
func (e *Engine) ExportTrace(target string) (string, error) {
	if e == nil {
		return "", fmt.Errorf("the session has no factory")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exportTraceLocked(target)
}

// exportTraceLocked is ExportTrace without the lock.
func (e *Engine) exportTraceLocked(target string) (string, error) {
	events := e.trace.Events()
	sessionID := e.ledger.SessionID
	workDir := e.opts.WorkDir

	if len(events) == 0 {
		return "No trace in this session yet; there is nothing to export.", nil
	}

	if target == "" {
		target = filepath.Join(workDir, ".benett", "factories", ".traces", sessionID+".jsonl")
	} else if !filepath.IsAbs(target) {
		target = filepath.Join(workDir, target)
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(target), err)
	}
	if err := os.WriteFile(target, []byte(TraceToJSONL(events)), 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", target, err)
	}

	return "Wrote " + itoa(len(events)) + " redacted trace events to " + target + ".\n" +
		"Move it to <factory-id>/tests/<name>.jsonl to make it a replay fixture, then run /factory check.", nil
}

// Report renders the cross-session scoreboard.
func (e *Engine) Report(asJSON bool) string {
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reportLocked(asJSON)
}

// reportLocked is Report without the lock.
func (e *Engine) reportLocked(asJSON bool) string {
	var ledgers []*Ledger
	if e.opts.StateDir != "" {
		persisted, warnings := e.store.Ledgers()
		e.warnings = append(e.warnings, warnings...)
		ledgers = persisted
	}
	// The live ledger is the truth for this session and replaces the
	// stored copy of the same id.
	present := false
	for i, ledger := range ledgers {
		if ledger.SessionID == e.ledger.SessionID {
			ledgers[i] = e.ledger
			present = true
			break
		}
	}
	if !present {
		ledgers = append(ledgers, e.ledger)
	}

	return RenderReport(BuildReport(ledgers), asJSON)
}

// Lint reports the findings of the library.
func (e *Engine) Lint() []LintFinding {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.registry.Lint()
}

// Trust returns the approval of a factory of the project.
func (e *Engine) Trust(factoryID string) string {
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.approvals()[factoryID]
}

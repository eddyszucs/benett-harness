package factories

import (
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
	globs    *globMatcher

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
		globs:      &globMatcher{},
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
		Context:      PredicateContext{ProjectRoot: e.opts.WorkDir, Config: e.registry.Config(), VCS: vcs, SourceTool: e.opts.SourceTool, globs: e.globs},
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

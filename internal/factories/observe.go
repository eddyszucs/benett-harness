package factories

import (
	"time"
)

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
	ctx := PredicateContext{ProjectRoot: e.opts.WorkDir, Config: e.registry.Config(), VCS: vcs, SourceTool: e.opts.SourceTool, globs: e.globs}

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

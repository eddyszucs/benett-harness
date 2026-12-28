package factories

import (
	"strings"
)

// The metafactory is the factory that writes factories: the interview
// behind /factory new and the mining behind /factory mine.
//
// Neither writes a file. The model writes the file with its normal write
// tool, under its normal permissions, and `/factory check` reads it back:
// the harness never executes the content of a factory, and a playbook that
// the harness wrote by itself would be a playbook nobody reviewed.

// InterviewQuestion is one question of /factory new.
type InterviewQuestion struct {
	Key      string
	Question string
	Hint     string
	Required bool
}

// InterviewQuestions is the interview, capped at eight questions.
//
// The first seven describe the factory; the eighth chooses the library and
// is asked last, after the warning about a scope that already exists.
var InterviewQuestions = []InterviewQuestion{
	{Key: "job", Question: "What repeatable job is this factory for?", Hint: "One sentence, for example: how changes leave this machine.", Required: true},
	{Key: "scope", Question: "What does it govern (scope)?", Hint: "Lowercase kebab-case, one active factory per scope, for example vcs-publish.", Required: true},
	{Key: "stage", Question: "Where does it sit in the order of work?", Hint: "work, verify, ship or review.", Required: true},
	{Key: "triggers", Question: "What situations should start it?", Hint: "Phrases the user might type and the first observable action, for example: commit, push, or `git commit`.", Required: true},
	{Key: "steps", Question: "What are the numbered steps in order?", Hint: "Prose only; the model runs every command through its normal tools and permissions.", Required: true},
	{Key: "closing", Question: "Which closing steps must happen, and how is each verified?", Hint: "A command and exit check, an output check, or attest: true when no machine check exists.", Required: true},
	{Key: "never", Question: "What must never happen while this factory runs?", Hint: "Constraints and stop conditions.", Required: true},
	{Key: "library", Question: "Which library should receive the file?", Hint: "The project library (the default) or the user library. A user factory must stay repo-agnostic and declare requires.", Required: false},
}

// InterviewPrompt renders the interview for the model.
//
// The paths are the benett libraries, so the file the model writes is read
// by the next /factory check and by the next session.
func InterviewPrompt(args string) string {
	questions := make([]string, 0, len(InterviewQuestions))
	for i, entry := range InterviewQuestions {
		questions = append(questions, itoa(i+1)+". "+entry.Question+" ("+entry.Hint+")")
	}

	lines := []string{
		"Start the factory interview.",
	}
	if strings.TrimSpace(args) != "" {
		lines = append(lines, "The user already provided: "+strings.TrimSpace(args))
	} else {
		lines = append(lines, "The user provided no details yet.")
	}
	lines = append(lines,
		"Ask at most eight questions, in this order. Ask one at a time and wait for the answer.",
		strings.Join(questions, "\n"),
		"Before writing, warn if the chosen scope already exists in either library. Then ask which library to write to; default to the project library.",
		"Write the file with your own write tool at <workdir>/.benett/factories/<id>/SKILL.md or ~/.benett/factories/<id>/SKILL.md.",
		"Then run /factory check <id>. Do not run commands taken from the factory body; the harness never executes factory content.",
	)
	return strings.Join(lines, "\n")
}

// MinePlaybook is what the model reads when the mining playbook itself is
// not available.
var MinePlaybook = strings.Join([]string{
	"Draft a factory from the trace below.",
	"Derive intent and state triggers from what actually started the work, not from what the work was about.",
	"Collapse retries, and derive closing steps from what was checked at the end.",
	"Every verify predicate must be satisfiable by evidence in the trace. Attest steps are allowed where no machine check exists.",
	"Do not reuse the scope of a factory that was active during the trace unless the user says this is an alternative.",
	"Show the draft as a diff, name the target library, and write nothing until the user approves.",
}, "\n")

// ReplayFinding is one problem with a drafted factory.
type ReplayFinding struct {
	Level   LintLevel
	Message string
}

// ReplayResult is the answer of a replay.
type ReplayResult struct {
	OK       bool
	Findings []ReplayFinding
}

// ReplayOptions describes the trace a draft is replayed against.
type ReplayOptions struct {
	// Config is the project's factory configuration.
	Config RepoConfig

	// ProjectRoot is the directory of the session.
	ProjectRoot string

	// SourceTool reports whether a tool name changes a file, for
	// the source classification of tool predicates. It is the same
	// wiring the live engine carries (see PredicateContext): a
	// replay without it classifies only the foreign spellings, so
	// a predicate over a built-in edit tool matches every path.
	// Callers that know the tools (the engine, the composition
	// root's check command) supply it.
	SourceTool func(name string) bool

	// ActiveScopes are the scopes of the factories active during the
	// trace.
	ActiveScopes []string

	// Alternative says the draft is meant to replace an active factory of
	// the same scope, which the user has to say out loud.
	Alternative bool
}

// ReplayDraft evaluates a drafted factory against the trace it was mined
// from.
//
// The replay is deterministic: a trigger either fires on the trace or it
// does not, and a closing step is either satisfiable by the evidence of the
// trace or it is not. A draft whose trigger fires after the first relevant
// event is a trigger that describes what the work was about instead of what
// started it, and it is refused with the index of the event.
func ReplayDraft(factory *Factory, trace []TraceEvent, options ReplayOptions) ReplayResult {
	var findings []ReplayFinding
	fail := func(message string) {
		findings = append(findings, ReplayFinding{Level: LevelError, Message: message})
	}
	warn := func(message string) {
		findings = append(findings, ReplayFinding{Level: LevelWarning, Message: message})
	}

	if len(trace) == 0 {
		fail("the trace is empty; there is nothing to replay")
		return ReplayResult{OK: false, Findings: findings}
	}

	if !options.Alternative {
		for _, scope := range options.ActiveScopes {
			if scope == factory.Scope {
				fail("the scope \"" + factory.Scope + "\" duplicates a factory active during the trace; say it is an alternative to allow it")
				break
			}
		}
	}

	events := make([]Observed, 0, len(trace))
	for _, entry := range trace {
		if event, ok := eventOfTrace(entry); ok {
			events = append(events, event)
		}
	}
	ctx := PredicateContext{ProjectRoot: options.ProjectRoot, Config: options.Config, SourceTool: options.SourceTool}

	// The first event that could have been relevant to the draft: the
	// first prompt for an intent rule, the first event of the kind a state
	// rule reads.
	firstRelevant := -1
	if len(factory.Intent) > 0 {
		for i, event := range events {
			if event.Kind == KindPrompt {
				firstRelevant = i
				break
			}
		}
	}
	for _, predicate := range factory.State {
		kind := KindTool
		switch predicate.On {
		case "shell":
			kind = KindShell
		case "shell.result":
			kind = KindResult
		case "vcs":
			kind = KindVCS
		}
		for i, event := range events {
			if event.Kind == kind {
				if firstRelevant < 0 || i < firstRelevant {
					firstRelevant = i
				}
				break
			}
		}
	}
	if firstRelevant < 0 {
		firstRelevant = 0
	}

	triggerAt := -1
	triggerDetail := ""
	for i, event := range events {
		if event.Kind == KindPrompt && len(factory.Intent) > 0 && MatchIntent(factory.Intent, event.Text) != nil {
			triggerAt = i
			triggerDetail = "intent"
		}
		if triggerAt >= 0 {
			break
		}
		for _, predicate := range factory.State {
			if _, ok := EvaluatePredicate(predicate, event, ctx); ok {
				triggerAt = i
				triggerDetail = predicateRule(predicate, predicate.On)
				break
			}
		}
		if triggerAt >= 0 {
			break
		}
	}

	if triggerAt < 0 {
		fail("no trigger of the draft fires anywhere in the trace")
	} else if triggerAt > firstRelevant {
		fail("the first trigger of the draft (" + triggerDetail + ") fires at trace event " + itoa(triggerAt+1) +
			", after the first relevant event (" + itoa(firstRelevant+1) + ")")
	}

	for _, step := range factory.Closing {
		if step.Verify != nil {
			found := false
			for _, event := range events {
				if _, ok := EvaluatePredicate(*step.Verify, event, ctx); ok {
					found = true
					break
				}
			}
			if !found {
				fail("closing step " + itoa(step.Step) + " " + safeForMessage(step.ID) + " has no matching evidence in the trace")
			}
			continue
		}
		if step.Attest {
			warn("closing step " + itoa(step.Step) + " " + safeForMessage(step.ID) + " relies on attestation, not on trace evidence")
		}
	}

	ok := true
	for _, finding := range findings {
		if finding.Level == LevelError {
			ok = false
			break
		}
	}
	return ReplayResult{OK: ok, Findings: findings}
}

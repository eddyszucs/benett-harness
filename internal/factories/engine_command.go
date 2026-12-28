package factories

import (
	"fmt"
	"path/filepath"
	"strings"
)

// This file is the /factory command.
//
// A command is not a model call: the harness answers it, because the answer
// is a fact about the session and not a request for the model to write
// prose about. Two commands do reach the model, and they do it by turning
// into the prompt of a run: an explicit load, the interview and the mining.
// The reply is a text the interface shows, not a message of the
// conversation.

// CommandResult is the answer of a factory command.
type CommandResult struct {
	// Output is the text the user reads. It does not enter the
	// conversation: the ledger is the record of a command, and a resumed
	// session does not pretend the harness spoke.
	Output string

	// Prompt is the request the command hands to the model. When it is
	// set, Output is not printed.
	Prompt string
}

// IsCommand reports whether a message is a factory command.
func IsCommand(text string) bool {
	name, _, ok := parseSlashCommand(text)
	return ok && strings.EqualFold(name, "factory")
}

// parseSlashCommand returns the command a message starts with.
func parseSlashCommand(text string) (name, args string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		return "", "", false
	}
	if index := strings.IndexFunc(trimmed, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }); index >= 0 {
		return trimmed[:index], strings.TrimSpace(trimmed[index:]), true
	}
	return trimmed, "", true
}

// Command answers a /factory command.
func (e *Engine) Command(text string) (CommandResult, error) {
	if e == nil {
		return CommandResult{Output: "the session has no factories"}, nil
	}

	_, args, _ := parseSlashCommand(text)
	tokens := tokenize(args)
	if len(tokens) == 0 {
		return CommandResult{Output: e.listFactories()}, nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	switch tokens[0] {
	case "list":
		return CommandResult{Output: e.listFactories()}, nil

	case "status":
		return CommandResult{Output: RenderStatus(e.ledger, arg(tokens, 1))}, nil

	case "why":
		return CommandResult{Output: RenderWhy(e.ledger, arg(tokens, 1))}, nil

	case "show":
		if id := arg(tokens, 1); id != "" {
			output, err := e.showLocked(id)
			if err != nil {
				return CommandResult{Output: err.Error()}, nil
			}
			return CommandResult{Output: output}, nil
		}
		run, err := e.resolveRun("", true)
		if err != nil {
			return CommandResult{Output: err.Error()}, nil
		}
		output, err := e.showLocked(run.Factory.ID)
		if err != nil {
			return CommandResult{Output: err.Error()}, nil
		}
		return CommandResult{Output: output}, nil

	case "pause":
		return CommandResult{Output: e.pauseOrResume(tokens[1:], "pause")}, nil

	case "resume":
		return CommandResult{Output: e.pauseOrResume(tokens[1:], "resume")}, nil

	case "skip":
		return CommandResult{Output: e.skip(tokens[1:])}, nil

	case "off":
		return CommandResult{Output: e.off(tokens[1:])}, nil

	case "check":
		return CommandResult{Output: e.check(arg(tokens, 1))}, nil

	case "approve":
		return CommandResult{Output: e.approve(arg(tokens, 1))}, nil

	case "revoke":
		return CommandResult{Output: e.revoke(arg(tokens, 1))}, nil

	case "new":
		return e.newFactory(strings.Join(tokens[1:], " "))

	case "mine":
		return e.mine()

	case "report":
		asJSON := false
		for _, token := range tokens[1:] {
			if token == "--json" {
				asJSON = true
			}
		}
		return CommandResult{Output: e.reportLocked(asJSON)}, nil

	case "export":
		output, err := e.exportTraceLocked(arg(tokens, 1))
		if err != nil {
			return CommandResult{Output: "Cannot export the trace: " + err.Error()}, nil
		}
		return CommandResult{Output: output}, nil

	case "forget":
		return CommandResult{Output: e.forget(arg(tokens, 1))}, nil
	}

	// Not a subcommand: the first word is the id of a factory to load.
	return e.loadExplicit(tokens[0], strings.Join(tokens[1:], " "))
}

// listFactories renders the libraries.
func (e *Engine) listFactories() string {
	return RenderList(e.registry, e.opts.ProjectDir, e.opts.GlobalDir)
}

// pauseOrResume suspends or restores runs.
func (e *Engine) pauseOrResume(args []string, action string) string {
	all := false
	id := ""
	for _, arg := range args {
		if arg == "--all" {
			all = true
			continue
		}
		if id == "" {
			id = arg
		}
	}

	if all {
		var changed []string
		for _, run := range e.ledger.OrderedRuns() {
			if run.State == RunClosed {
				continue
			}
			if applyPause(action, run) {
				changed = append(changed, run.Factory.ID)
			}
		}
		e.persist()
		if len(changed) == 0 {
			return "No factory could be " + action + "d."
		}
		return capitalize(action) + "d: " + strings.Join(changed, ", ") + "."
	}

	run, err := e.resolveRun(id, true)
	if err != nil {
		return err.Error()
	}
	changed := applyPause(action, run)
	e.persist()
	if !changed {
		return run.Factory.ID + " is " + string(run.State) + "; cannot " + action + "."
	}
	return capitalize(action) + "d " + run.Factory.ID + "."
}

// applyPause pauses or resumes one run and reports whether it changed.
func applyPause(action string, run *Run) bool {
	if action == "pause" {
		return PauseRun(run)
	}
	return ResumeRun(run)
}

// skip records a user decision that a closing step is not required.
func (e *Engine) skip(args []string) string {
	reason := ""
	var head []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--reason" {
			reason = strings.Join(args[i+1:], " ")
			break
		}
		if strings.HasPrefix(arg, "--reason=") {
			reason = strings.TrimPrefix(arg, "--reason=")
			break
		}
		head = append(head, arg)
	}
	if strings.TrimSpace(reason) == "" {
		return "Usage: /factory skip [<id>] <step> --reason <text>"
	}
	if len(head) == 0 {
		return "Usage: /factory skip [<id>] <step> --reason <text>"
	}

	id := ""
	stepToken := ""
	live := 0
	for _, run := range e.ledger.OrderedRuns() {
		if run.State != RunClosed {
			live++
		}
	}
	if isDigits(head[0]) {
		if live > 1 {
			return "More than one factory is active (" + e.activeIDs() + "); pass the factory id."
		}
		stepToken = head[0]
	} else {
		id = head[0]
		if len(head) > 1 {
			stepToken = head[1]
		}
	}

	run, err := e.resolveRun(id, true)
	if err != nil {
		return err.Error()
	}
	step, ok := parseDigits(stepToken)
	if !ok {
		return "Step \"" + stepToken + "\" does not exist for " + run.Factory.ID + "."
	}
	if _, ok := run.Steps[step]; !ok {
		return "Step \"" + stepToken + "\" does not exist for " + run.Factory.ID + "."
	}
	SkipStep(run, step, reason, e.now())
	e.persist()

	suffix := ""
	if closingStepOf(run.Factory, step) == nil {
		suffix = " (this is not a closing step)"
	}
	return "Recorded step " + itoa(step) + " for " + run.Factory.ID + " as not required. Reason: " + reason + suffix
}

// off closes runs as abandoned.
func (e *Engine) off(args []string) string {
	all := false
	for _, arg := range args {
		if arg == "--all" {
			all = true
		}
	}

	if all {
		var closed []string
		for _, run := range e.ledger.OrderedRuns() {
			if run.State == RunClosed {
				continue
			}
			CloseRun(run, OutcomeAbandoned)
			closed = append(closed, run.Factory.ID)
		}
		e.persist()
		if len(closed) == 0 {
			return "No factory is active."
		}
		return "Closed as abandoned: " + strings.Join(closed, ", ") + "."
	}

	id := ""
	if len(args) > 0 {
		id = args[0]
	}
	run, err := e.resolveRun(id, true)
	if err != nil {
		return err.Error()
	}
	CloseRun(run, OutcomeAbandoned)
	e.persist()
	return "Closed " + run.Factory.ID + " as abandoned."
}

// loadExplicit loads a factory by name.
func (e *Engine) loadExplicit(id, args string) (CommandResult, error) {
	factory, ok := e.registry.Get(id)
	if !ok {
		ids := make([]string, 0)
		for _, candidate := range e.registry.All() {
			ids = append(ids, candidate.ID)
		}
		near := Closest(id, ids, 3)
		message := "Unknown factory \"" + id + "\"."
		if len(near) > 0 {
			message += " Closest: " + strings.Join(near, ", ") + "."
		}
		return CommandResult{Output: message + "\nRun /factory list to see the libraries."}, nil
	}

	if !factory.Valid {
		var errors []string
		for _, finding := range factory.Lint {
			if finding.Level == LevelError {
				errors = append(errors, "- "+finding.Rule+": "+finding.Message)
			}
		}
		return CommandResult{Output: "The factory \"" + id + "\" has lint errors; refusing to load it.\n" + strings.Join(errors, "\n")}, nil
	}
	if factory.Layer == LayerProject && !factory.Trusted {
		return CommandResult{Output: e.untrustedMessage(factory)}, nil
	}
	if !factory.Usable {
		return CommandResult{Output: "The factory \"" + id + "\" is unusable here: " + safeForMessage(factory.UnusableReason) + "."}, nil
	}

	at := e.now()
	e.activate(factory, ModeExplicit, Evidence{
		Rule:   "explicit",
		Detail: "user command /factory " + id,
		At:     at,
		Mode:   ModeExplicit,
	}, true)
	e.persist()

	prompt := strings.TrimSpace(args)
	if prompt == "" {
		prompt = "Continue with the " + factory.ID + " factory for this task."
	}
	return CommandResult{Prompt: prompt}, nil
}

// untrustedMessage renders what a user reads before approving a factory of
// the project.
func (e *Engine) untrustedMessage(factory *Factory) string {
	return strings.Join([]string{
		"The factory \"" + factory.ID + "\" is in this repository and has not been approved in this project.",
		"It cannot be injected by intent or state until you approve this exact content hash (" + factory.Hash + ").",
		"Review the file before approving:",
		"",
		factory.FileText,
		"",
		"Approve with: /factory approve " + factory.ID,
		"Approval is stored under ~/.benett, never by the repository.",
	}, "\n")
}

// approve records the approval of a project factory.
//
// The approval is saved before it is honored: a trust store that cannot be
// written must not become an approval for the rest of the session that the
// next session does not have.
func (e *Engine) approve(id string) string {
	if id == "" {
		return "Usage: /factory approve <id>"
	}
	factory, ok := e.registry.Get(id)
	if !ok {
		return "Unknown factory \"" + id + "\"."
	}
	if factory.Layer != LayerProject {
		return "The factory \"" + id + "\" is " + string(factory.Layer) + " and already trusted."
	}

	next := copyTrust(e.trust)
	if next[e.projectKey] == nil {
		next[e.projectKey] = map[string]string{}
	}
	next[e.projectKey][id] = factory.Hash
	if err := e.store.SaveTrust(next); err != nil {
		return "Cannot save the approval: " + err.Error()
	}
	e.trust = next
	if err := e.reloadRegistry(); err != nil {
		return "Cannot reload the factories: " + err.Error()
	}

	warning := ""
	if !factory.Valid {
		warning = "\nWarning: the file still has lint errors and remains unusable."
	}
	return "Approved \"" + id + "\" for this project at content hash " + factory.Hash + "." + warning
}

// revoke removes the approval of a project factory.
func (e *Engine) revoke(id string) string {
	if id == "" {
		return "Usage: /factory revoke <id>"
	}
	if e.trust[e.projectKey] == nil || e.trust[e.projectKey][id] == "" {
		return "The factory \"" + id + "\" has no approval in this project."
	}

	next := copyTrust(e.trust)
	delete(next[e.projectKey], id)
	if err := e.store.SaveTrust(next); err != nil {
		return "Cannot save the approval: " + err.Error()
	}
	e.trust = next
	if err := e.reloadRegistry(); err != nil {
		return "Cannot reload the factories: " + err.Error()
	}
	return "Revoked the approval of \"" + id + "\". A run that is already active keeps its snapshot until it closes."
}

// copyTrust returns a copy of the trust store, so a failed save does not
// leave the session believing an approval that the next session will not
// find.
func copyTrust(trust map[string]map[string]string) map[string]map[string]string {
	copied := make(map[string]map[string]string, len(trust))
	for project, entries := range trust {
		clean := make(map[string]string, len(entries))
		for id, hash := range entries {
			clean[id] = hash
		}
		copied[project] = clean
	}
	return copied
}

// newFactory starts the interview.
func (e *Engine) newFactory(args string) (CommandResult, error) {
	factory, ok := e.registry.Get("metafactory-new")
	if !ok || !factory.Usable {
		return CommandResult{Output: "The metafactory-new playbook is not available. Run /factory check metafactory-new."}, nil
	}

	at := e.now()
	e.activate(factory, ModeExplicit, Evidence{
		Rule:   "command:new",
		Detail: "/factory new",
		At:     at,
		Mode:   ModeExplicit,
	}, true)
	e.persist()

	scopes := map[string]bool{}
	for _, candidate := range e.registry.All() {
		if candidate.Scope != "" {
			scopes[candidate.Scope] = true
		}
	}
	existing := make([]string, 0, len(scopes))
	for scope := range scopes {
		existing = append(existing, scope)
	}
	sortStrings(existing)

	prompt := InterviewPrompt(args)
	if len(existing) > 0 {
		prompt += "\nExisting scopes in this project: " + strings.Join(existing, ", ") + ". Warn before reusing one."
	}
	return CommandResult{Prompt: prompt}, nil
}

// mine drafts a factory from the trace of the session.
func (e *Engine) mine() (CommandResult, error) {
	trace := e.trace.Events()
	if len(trace) == 0 {
		return CommandResult{Output: "No trace in this session yet; there is nothing to mine."}, nil
	}

	capped := trace
	if len(capped) > 400 {
		capped = capped[len(capped)-400:]
	}

	activeScopes := make([]string, 0)
	for _, run := range e.ledger.OrderedRuns() {
		if run.State != RunClosed {
			activeScopes = append(activeScopes, run.Factory.Scope)
		}
	}
	e.mining = &miningState{trace: capped, activeScopes: activeScopes}

	playbook := ""
	if factory, ok := e.registry.Get("metafactory-mine"); ok && factory.Usable {
		at := e.now()
		e.activate(factory, ModeExplicit, Evidence{
			Rule:   "command:mine",
			Detail: "/factory mine",
			At:     at,
			Mode:   ModeExplicit,
		}, true)
		e.persist()
	} else {
		playbook = MinePlaybook + "\n\n"
	}

	text := TraceAsText(capped)
	if len(text) > 20000 {
		text = text[:20000] + fmt.Sprintf("\n…[trace truncated; %d events total]", len(capped))
	}

	return CommandResult{Prompt: playbook + "Draft a factory from this trace. The trace has " +
		itoa(len(capped)) + " events.\n\n<trace>\n" + text + "\n</trace>"}, nil
}

// check lints the library and replays the trace of the last mining.
func (e *Engine) check(id string) string {
	findings := e.registry.Lint()

	if id != "" {
		factory, ok := e.registry.Get(id)
		if !ok {
			return "Unknown factory \"" + id + "\"."
		}
		lines := []string{id + " (" + string(factory.Layer) + "): "}
		if factory.Valid {
			lines[0] += "lint ok"
		} else {
			lines[0] += "lint failed"
		}
		for _, finding := range factory.Lint {
			lines = append(lines, "  "+string(finding.Level)+" "+finding.Rule+": "+finding.Message)
		}
		for _, finding := range findings {
			if finding.Rule == "collision" && strings.HasPrefix(finding.Message, id+":") {
				lines = append(lines, "  "+string(finding.Level)+" "+finding.Rule+": "+finding.Message)
			}
		}
		if len(factory.Lint) == 0 {
			lines = append(lines, "  no findings")
		}
		if factory.Layer == LayerProject && !factory.Trusted {
			lines = append(lines, "  untrusted in this project; use /factory approve")
		}
		if !factory.Usable && factory.UnusableReason != "" {
			lines = append(lines, "  unusable: "+safeForMessage(factory.UnusableReason))
		}
		if e.mining != nil {
			replay := ReplayDraft(factory, e.mining.trace, ReplayOptions{
				Config:       e.registry.Config(),
				ProjectRoot:  e.opts.WorkDir,
				ActiveScopes: e.mining.activeScopes,
				SourceTool:   e.opts.SourceTool,
			})
			status := "ok"
			if !replay.OK {
				status = "failed"
			}
			lines = append(lines, "", "replay against the trace of the last /factory mine: "+status)
			for _, finding := range replay.Findings {
				lines = append(lines, "  "+string(finding.Level)+": "+finding.Message)
			}
		}
		return strings.Join(lines, "\n")
	}

	lines := []string{}
	if len(findings) == 0 {
		lines = append(lines, "All factories pass lint.")
	} else {
		for _, finding := range findings {
			lines = append(lines, string(finding.Level)+" "+finding.Rule+": "+finding.Message)
		}
	}

	samples := e.opts.SamplePrompts
	if len(samples) == 0 {
		samples = []string{
			"fix the bug in the parser",
			"implement this feature",
			"commit and push these changes",
			"open a pull request",
			"review my changes",
			"run the test suite",
			"don't push yet, just review the diff",
		}
	}

	lines = append(lines, "", "Intent matcher dry run:")
	for _, sample := range samples {
		var matches []string
		for _, factory := range e.registry.All() {
			explanation := ExplainIntent(factory.Intent, sample)
			if explanation.Match != nil {
				matches = append(matches, factory.ID+" ("+explanation.Match.Rule+": "+explanation.Match.Detail+")")
				continue
			}
			for _, suppression := range explanation.Suppressions {
				matches = append(matches, factory.ID+" suppressed ("+suppression.Reason+": "+suppression.Detail+")")
			}
		}
		answer := "no factory"
		if len(matches) > 0 {
			answer = strings.Join(matches, "; ")
		}
		lines = append(lines, "  \""+sample+"\" -> "+answer)
	}

	lines = append(lines, "",
		"There is no CI event. A CI factory can only fire from a shell result or from an explicit load.")
	return strings.Join(lines, "\n")
}

// forget removes the persisted state of a session.
//
// The target is a session id and nothing else. It is joined into a path
// under the state directory, so a value that carries a separator or a
// parent reference would leave it: "/factory forget ../../../x" must not
// delete a file outside the store, and the check is a refusal and not a
// cleanup.
func (e *Engine) forget(target string) string {
	if target == "" || target == "current" {
		target = e.ledger.SessionID
	}
	if !validSessionID(target) {
		return "Invalid session id \"" + target + "\": a session id is letters, digits and dashes."
	}
	path := filepath.Join(e.store.Dir(), ledgerDir, target+".json")
	if err := removeFile(path); err != nil {
		return "Cannot forget " + target + ": " + err.Error()
	}
	if target == e.ledger.SessionID {
		e.ledger.Runs = map[string]*Run{}
		e.ledger.Candidates = nil
		e.persist()
	}
	return "Forgot the persisted ledger of " + target + "."
}

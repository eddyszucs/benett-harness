package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// MarkLoaded records that the schemas of the named deferred tools have been
// loaded, so the next request offers them to the model.
func (l *Loop) MarkLoaded(names []string) {
	l.loadedTools.markLoaded(names)
}

// IsLoaded reports whether the schema of the named deferred tool has been
// loaded.
func (l *Loop) IsLoaded(name string) bool {
	return l.loadedTools.has(name)
}

// allowServerSearch asks whether the session may use the web search of the
// provider.
//
// The search of a provider runs on the servers of the provider: the harness
// cannot ask about each of the searches, and it cannot know what the pages
// say before they are read. The session therefore asks once, before the
// first request that can search, and the answer lasts for the session.
//
// The decision goes through the permission manager like every other
// decision of the session, so the rule that allows it is a rule of the
// allowlist and not a special case of the loop.
func (l *Loop) allowServerSearch(ctx context.Context) bool {
	// Plan mode is read-only: the search of the provider runs on the
	// servers of the provider and brings third-party pages into the
	// context, so it is off there whatever the session answered in
	// another mode. The cached answer is not touched: leaving plan
	// mode re-asks through the mode change that reset it.
	if l.mode() == permission.ModePlan {
		return false
	}
	if l.serverSearchDecided.Load() {
		return l.serverSearchAllowed.Load()
	}
	l.serverSearchDecided.Store(true)

	searcher, ok := l.provider.(provider.WebSearcher)
	if !ok || !searcher.ServerWebSearch() {
		return false
	}

	call := provider.Content{
		Type: provider.BlockToolUse,
		ID:   "server_web_search",
		Name: "web_search",
		Input: map[string]any{
			"source": "provider",
			"detail": "the provider searches the web on its own servers: " +
				"the pages it finds land in the context of the model",
		},
	}

	// The reason travels with the arguments and not with the note of a
	// third party: the note of a third party always asks the user, and
	// a rule of the allowlist that names the search has to be honored.
	verdict, err := l.decide(ctx, call, ask{})
	if err != nil {
		l.notice("the web search of the provider could not be asked about: " + err.Error())
		return false
	}

	allowed := verdict.Decision == permission.Allow
	l.serverSearchAllowed.Store(allowed)
	if !allowed {
		l.notice("the web search of the provider is off for this session.")
	}

	return allowed
}

// ResetServerSearchDecision forgets the cached answer about the search
// of the provider.
//
// A mode change calls it: the answer was given under the old mode's
// rules, and the next request that can search asks again instead of
// reusing it.
func (l *Loop) ResetServerSearchDecision() {
	l.serverSearchAllowed.Store(false)
	l.serverSearchDecided.Store(false)
}

// subagentSink returns the sink of the session when it reports the life of
// the subagents.
// The sink of the session is the one thing that renders the run, and a sink
// that does not care about the subagents is not broken.
func (l *Loop) subagentSink() SubagentSink {
	if sink, ok := l.sink.(SubagentSink); ok {
		return sink
	}
	return nil
}

// addUsage adds the token accounting of a subagent to the accounting of the
// session.
//
// The spend of a child is part of the spend of the session: the tokens left
// the machine, even though the conversation of the child stays in the child.
func (l *Loop) addUsage(u provider.Usage) {
	l.usage.mu.Lock()
	l.addUsageLocked(u)
	l.usage.mu.Unlock()
}

// addUsageLocked accumulates one call into the aggregate accounting. The
// caller holds usageMu. The aggregate follows provider.Usage semantics: the
// input is uncached and the cache counters stay apart, so the total input is
// TotalInputTokens().
func (l *Loop) addUsageLocked(u provider.Usage) {
	l.usage.total.InputTokens += u.InputTokens
	l.usage.total.OutputTokens += u.OutputTokens
	l.usage.total.CacheReadTokens += u.CacheReadTokens
	l.usage.total.CacheCreationTokens += u.CacheCreationTokens
}

// addModelUsage adds one call's accounting to the accounting of its model.
func (l *Loop) addModelUsage(model string, u provider.Usage) {
	l.usage.mu.Lock()
	l.addModelUsageLocked(model, u)
	l.usage.mu.Unlock()
}

// addModelUsageMap merges a per-model accounting map into the session's,
// used for a subagent whose calls may have switched model mid-run.
func (l *Loop) addModelUsageMap(byModel map[string]provider.Usage) {
	l.usage.mu.Lock()
	defer l.usage.mu.Unlock()
	for model, u := range byModel {
		l.addModelUsageLocked(model, u)
	}
}

// addModelUsageLocked accumulates one call into the per-model accounting.
// The caller holds usageMu.
func (l *Loop) addModelUsageLocked(model string, u provider.Usage) {
	if model == "" {
		model = "unknown"
	}
	if l.usage.byModel == nil {
		l.usage.byModel = map[string]provider.Usage{}
	}
	current := l.usage.byModel[model]
	current.InputTokens += u.InputTokens
	current.OutputTokens += u.OutputTokens
	current.CacheReadTokens += u.CacheReadTokens
	current.CacheCreationTokens += u.CacheCreationTokens
	if u.Unmeasured {
		current.Unmeasured = true
	}
	l.usage.byModel[model] = current
}

// qualifiedModel returns the qualified "provider/model" id of a model of
// the loop. A model that already starts with the provider prefix is returned
// unchanged; a vendor-prefixed model id of an OpenRouter-style provider
// ("amazon/ergo-1.0:tee") is qualified like any other model.
func (l *Loop) qualifiedModel(model string) string {
	if model == "" {
		model = l.model
	}
	if model == "" || l.providerName == "" || strings.HasPrefix(model, l.providerName+"/") {
		return model
	}
	return l.providerName + "/" + model
}

// SetApprover installs the approver that asks the user when the permission
// layer says "prompt".
//
// The interactive session installs it after the loop is built, because the
// approval modal belongs to the TUI and the TUI only exists once its program
// is running.
func (l *Loop) SetApprover(a permission.Approver) {
	l.approver = a
}

// SetSink installs the event sink the run reports to.
//
// The interactive session installs it after the loop is built, for the same
// reason as the approver: the sink belongs to the interface that renders
// the events.
func (l *Loop) SetSink(s provider.EventSink) {
	l.sink = s
}

// Messages returns the conversation so far, oldest first.
func (l *Loop) Messages() []provider.Message {
	out := make([]provider.Message, len(l.messages))
	copy(out, l.messages)
	return out
}

// Usage returns the token accounting of the session so far.
//
// It is the sum of the accounting of every call the session made, in the
// provider.Usage convention: InputTokens is the uncached input, the cache
// counters are kept apart, and TotalInputTokens() is the whole input. It is
// what the status bar shows as the spend of the session.
func (l *Loop) Usage() provider.Usage {
	l.usage.mu.Lock()
	defer l.usage.mu.Unlock()
	return l.usage.total
}

// UsageByModel returns the token accounting of the session grouped by the
// qualified model that served each call.
//
// The result is a copy: the caller may read it while the session runs.
func (l *Loop) UsageByModel() map[string]provider.Usage {
	l.usage.mu.Lock()
	defer l.usage.mu.Unlock()
	out := make(map[string]provider.Usage, len(l.usage.byModel))
	for model, usage := range l.usage.byModel {
		out[model] = usage
	}
	return out
}

// ContextTokens returns the measured size of the context.
//
// The number comes from the provider: it is the input size of the last
// call, which is the size of the context that produced it.
func (l *Loop) ContextTokens() int {
	l.usage.mu.Lock()
	defer l.usage.mu.Unlock()
	return l.usage.contextTokens
}

// Restore puts a conversation back into the loop.
//
// A resumed session continues the previous one: the messages come back,
// the token accounting comes back, and so does the measurement of the
// context, so the compaction trigger knows where the session stands.
func (l *Loop) Restore(history History) {
	l.messages = append(l.messages, history.Messages...)

	// The tracker of the state block is derived again from the restored
	// messages: the transcript holds the tool calls and their results.
	l.restoreState(history.Messages)

	// The skills the previous session invoked come back by name: the
	// transcript holds the names, the registry of this session holds
	// the bodies, and the blocks are rebuilt from there.
	l.restoreInvokedSkills(history.InvokedSkills)

	l.usage.mu.Lock()
	l.usage.total = history.Usage
	l.usage.byModel = make(map[string]provider.Usage, len(history.UsageByModel))
	for model, usage := range history.UsageByModel {
		l.usage.byModel[model] = usage
	}
	l.usage.contextTokens = history.ContextTokens
	// The restored conversation is the growth anchor: everything in it
	// is already inside the restored measurement's conversation, and
	// only what arrives after the restore counts as growth.
	l.usage.anchor = len(l.messages)
	// The growth guard follows the restored conversation. A live
	// compaction records the measurement from before the summary was
	// written; a resumed one only has the transcript, which measures the
	// context after the compaction (zero right after a compaction event,
	// session/resume.go ContextTokens). When that measurement is zero the
	// baseline is unknown and lastCompaction is the -1 sentinel, so the
	// first measured call establishes it instead of compacting again at
	// once. A conversation that was not compacted starts at zero.
	switch {
	case !l.state.compacted:
		l.usage.lastCompaction = 0
	case history.ContextTokens > 0:
		l.usage.lastCompaction = history.ContextTokens
	default:
		l.usage.lastCompaction = -1
	}
	l.usage.requestModel = ""
	l.usage.mu.Unlock()
}

// normalizeEffort canonicalizes an effort level: trimmed, lower case, and
// "off" becomes the empty string.
func normalizeEffort(level string) string {
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "off" {
		return ""
	}
	return level
}

// SetEffort sets the reasoning effort level of the session: "none",
// "minimal", "low", "medium", "high", "xhigh", "max", or "off" (and the
// empty string). The stored level is the normalized request ("off" becomes
// empty); it is never clamped here. It reports whether the wire layer
// would send a reasoning setting for the current model and this level.
//
// A model that does not support the level is not an error: the setting is
// kept for a later switch and the wire layer sends nothing for the current
// model.
func (l *Loop) SetEffort(level string) (bool, error) {
	if l.Busy() {
		return false, errLoopBusy
	}
	normalized, err := config.NormalizeEffort(level)
	if err != nil {
		return false, err
	}
	l.effort = normalized
	return provider.EffortSendableFor(l.providerName, l.model, normalized, nil), nil
}

// Effort returns the reasoning effort level in use: a canonical level, or
// empty when it is off.
func (l *Loop) Effort() string {
	return l.effort
}

// Model returns the qualified model id in use, "provider/model".
func (l *Loop) Model() string {
	if l.providerName == "" || l.model == "" {
		return l.model
	}
	return l.providerName + "/" + l.model
}

// RequestModel returns the qualified model of the request in flight or of
// the last request the loop sent. A skill or command model override shows
// here for its turn; before any request and after a model switch it falls
// back to the configured model.
func (l *Loop) RequestModel() string {
	l.usage.mu.Lock()
	model := l.usage.requestModel
	l.usage.mu.Unlock()
	if model != "" {
		return model
	}
	return l.Model()
}

// setRequestModel records the model of the request that is about to be
// sent, so the sink can price a step by the model that actually served it.
func (l *Loop) setRequestModel(model string) {
	l.usage.mu.Lock()
	l.usage.requestModel = model
	l.usage.mu.Unlock()
}

// ContextWindow returns the context window of the current model in tokens.
// It always carries context semantics, not the compaction window: a model
// with a separate input limit reports the context window here.
func (l *Loop) ContextWindow() int {
	return l.contextWindow
}

// qualifyModel returns a model id as the session's provider names it: a
// model without the prefix of the loop's provider is qualified with it, and
// a model already prefixed with that provider, an empty model or a session
// without a provider is returned unchanged. A family predicate is not used:
// an OpenRouter vendor-prefixed id ("amazon/ergo-1.0:tee") is a model of the
// provider, not of a provider named "amazon", so it is qualified too and the
// window callbacks resolve the provider's own snapshot entry.
func (l *Loop) qualifyModel(model string) string {
	if model == "" || l.providerName == "" || strings.HasPrefix(model, l.providerName+"/") {
		return model
	}
	return l.providerName + "/" + model
}

// compactionWindowFor returns the window that drives the compaction
// threshold for a model: its context window, capped by the separate input
// limit of the model when one is known and smaller. Zero means no
// compaction. The context window itself is never changed by the input limit.
func (l *Loop) compactionWindowFor(model string, contextWindow int) int {
	if contextWindow <= 0 {
		return 0
	}
	if l.inputWindow != nil {
		if limit := l.inputWindow(l.qualifyModel(model)); limit > 0 && limit < contextWindow {
			return limit
		}
	}
	return contextWindow
}

// ContextOverride returns the session-only context-window override in
// tokens, or 0 when there is none.
func (l *Loop) ContextOverride() int {
	return l.contextOverride
}

// SetContextWindow sets a session-only override of the context window in
// tokens and returns the effective window. Zero clears the override and
// re-resolves the window of the current model: the windows lookup wins when
// it has a value; otherwise the base window (the last window resolved
// without an override) is used; as a last resort the prior effective window
// is kept.
//
// Negative tokens are refused. The override is a live-session setting (the
// composition root records it in the transcript so a resumed session
// restores it), and an explicit override survives a model switch.
func (l *Loop) SetContextWindow(tokens int) (effective int, err error) {
	if l.Busy() {
		return 0, errLoopBusy
	}
	if tokens < 0 {
		return 0, fmt.Errorf("invalid context window %d: want a positive token count, or 0/auto to clear the override", tokens)
	}

	window := tokens
	if tokens > 0 {
		l.contextOverride = tokens
	} else {
		l.contextOverride = 0
		window = l.contextWindow
		resolved := false
		if l.windows != nil {
			if w := l.windows(l.Model()); w > 0 {
				window = w
				l.baseContextWindow = w
				resolved = true
			}
		}
		if !resolved && l.baseContextWindow > 0 {
			window = l.baseContextWindow
		}
	}
	l.contextWindow = window
	l.minGrowth = window / 10
	return window, nil
}

// SetModel switches the session to another model mid-session and returns
// the previous qualified model and the context window of the new one.
//
// A qualified model may name another provider, and that provider has to be
// configured in the session: switching to a provider that is not in the
// running registry is refused with a message that names it and says to run
// /connect first. A bare model switches within the current provider, the
// same way a bare model resolves at launch.
//
// The conversation is not touched: only the model and the context budget
// of the calls that follow change. An explicit context-window override
// survives the switch: while it is set, the override is the effective window
// and the windows lookup of the new model only refreshes the base window a
// later clear falls back to.
func (l *Loop) SetModel(model string) (prev string, window int, err error) {
	if l.Busy() {
		return "", 0, errLoopBusy
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return "", 0, fmt.Errorf("no model given")
	}
	prev = l.Model()

	nextProvider := l.providerName
	nextModel := model
	nextClient := l.provider
	switched := false

	if idx := strings.Index(model, "/"); idx >= 0 {
		name := model[:idx]
		rest := model[idx+1:]
		if rest == "" {
			return "", 0, fmt.Errorf("model %q names no model", model)
		}
		if name == l.providerName {
			nextModel = rest
		} else {
			var p provider.Provider
			ok := false
			if l.modelProviders != nil {
				p, ok = l.modelProviders.Lookup(name)
			}
			if !ok {
				if provider.IsCatalogProvider(name) {
					return "", 0, fmt.Errorf(
						"provider %q is not configured in this session — run /connect first and restart benett", name)
				}
				return "", 0, fmt.Errorf("unknown provider %q: configure it or run /connect", name)
			}
			nextProvider = name
			nextModel = rest
			nextClient = p
			switched = true
		}
	}

	if nextClient == nil {
		return "", 0, fmt.Errorf("agent: no provider configured")
	}

	l.model = nextModel
	l.provider = nextClient
	l.providerName = nextProvider
	l.setRequestModel("")
	if switched {
		// The search of a provider is a capability of that provider: the
		// answer the user gave for the previous one does not carry over.
		l.ResetServerSearchDecision()
	}

	window = l.contextWindow
	if l.contextOverride > 0 {
		window = l.contextOverride
		if l.windows != nil {
			if w := l.windows(l.Model()); w > 0 {
				l.baseContextWindow = w
			}
		}
	} else {
		if l.windows != nil {
			if w := l.windows(l.Model()); w > 0 {
				window = w
			}
		}
		l.baseContextWindow = window
	}
	l.contextWindow = window
	l.minGrowth = window / 10
	return prev, window, nil
}

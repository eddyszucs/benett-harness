package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/prompt"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// ErrCompactionSkipped reports that a manual compaction was refused by the
// PreCompact hook of the user or of the project. The conversation is left
// uncompacted.
var ErrCompactionSkipped = errors.New("compaction was skipped")

// errCompactionSkipped is what compactNow returns when a PreCompact hook of
// the user or of the project refused the compaction. The auto path turns it
// into a notice and continues; the manual path exposes ErrCompactionSkipped.
var errCompactionSkipped = errors.New("compaction was skipped")

// skippedDetail returns the refusal text carried by a skipped compaction.
func skippedDetail(err error) string {
	return strings.TrimPrefix(err.Error(), errCompactionSkipped.Error()+": ")
}

// DefaultCompactionThreshold is the legacy fraction of the context window
// that triggered a compaction. It is no longer the silent default: an unset
// threshold uses the reserve rule (compactionCeiling), and only an explicit
// `agent.compaction_threshold` is read as a fraction.
const DefaultCompactionThreshold = 0.7

// DefaultKeepTail is the legacy number of messages kept verbatim after a
// compaction. It applies only when a session explicitly sets a message
// count; the default tail is a token budget (DefaultKeepTailTokens).
const DefaultKeepTail = 10

// DefaultKeepTailTokens is the estimated number of recent tokens kept
// verbatim after a compaction when no explicit message-count tail is set.
const DefaultKeepTailTokens = 20_000

const (
	// compactionReserveMin is the smallest reserve the ceiling rule
	// holds back from the window, and compactionReservePercent the
	// fraction of the window it holds back on large windows: the
	// reserve is the larger of the two.
	compactionReserveMin     = 16_000
	compactionReservePercent = 15

	// summaryMaxTokens reserves room for the summary itself: a summary
	// call that may only answer briefly drops the record it exists to
	// keep.
	summaryMaxTokens = 8192

	// summaryClipChars bounds one tool result in a rendered transcript:
	// the head and tail survive, the middle is announced as omitted.
	summaryClipChars = 2000

	// summaryFocusMaxBytes caps a /compact focus instruction.
	summaryFocusMaxBytes = 512

	// summaryOverflowDrops bounds how many oldest round groups the
	// summary call may drop while retrying an overflowing request.
	summaryOverflowDrops = 3
)

// compactionCeiling is the context size at which auto-compaction fires. An
// explicit fraction is honored as the fraction it always was; the reserve
// rule (the default) holds back max(16,000, 15% of the window) for the
// answer and for the growth between two calls. The reserve ceiling never
// falls below half the window, so a small window keeps a usable ceiling
// instead of a negative one.
func compactionCeiling(window int, fraction float64) int {
	if window <= 0 {
		return 0
	}
	if fraction > 0 {
		return int(float64(window) * fraction)
	}
	reserve := compactionReserveMin
	if byPercent := window * compactionReservePercent / 100; byPercent > reserve {
		reserve = byPercent
	}
	ceiling := window - reserve
	if half := window / 2; ceiling < half {
		ceiling = half
	}
	return ceiling
}

// The parts of the compaction framing that identify a summary. A message is
// the summary a compaction put at the head of the conversation only when it
// carries all of them: a user message that merely starts with the opening
// tag is an ordinary prompt.
const (
	compactionSummaryOpen  = "<conversation_summary>"
	compactionSummaryClose = "</conversation_summary>"
	compactionSummaryLead  = "The conversation so far was compacted to make room in the context window."
)

// compactionFraming is what wraps the summary of a compaction.
//
// The summary replaces the head of the conversation, and the model has to
// know that it is reading a record of what happened rather than a new
// instruction.
const compactionFraming = compactionSummaryOpen + `
` + compactionSummaryLead + `
What follows is the record of everything that happened before this point.

%s

Continue the task from here. The summary above is the record of the work
that was already done: do not start it over, and do not repeat the files
that were already touched.
` + compactionSummaryClose

// neutraliseSummaryTags escapes the framing tags inside a summary body, so
// a summary that quotes them cannot close (or reopen) its own framing.
func neutraliseSummaryTags(summary string) string {
	summary = strings.ReplaceAll(summary, compactionSummaryClose, "< /conversation_summary>")
	summary = strings.ReplaceAll(summary, compactionSummaryOpen, "< conversation_summary>")
	return summary
}

// effectiveContextTokens is the size the compaction trigger judges: the
// provider measurement plus the estimated growth since that measurement
// (the assistant answer and the tool results appended after it), or, for a
// provider that never reported usage, the estimate of the whole outgoing
// request once such a provider has actually been seen. A provider whose
// usage has not been seen yet has no signal at all: the first call goes
// out uncompacted, exactly as it did when only measurements counted.
func (l *Loop) effectiveContextTokens() (int, bool) {
	l.usage.mu.Lock()
	measured := l.usage.contextTokens
	anchor := l.usage.anchor
	unmeasured := l.usage.unmeasuredSeen
	l.usage.mu.Unlock()

	if measured > 0 {
		growth := 0
		if anchor >= 0 && anchor < len(l.messages) {
			growth = provider.EstimateMessagesTokens(l.messages[anchor:])
		}
		return measured + growth, true
	}
	if unmeasured {
		return l.estimateCurrentRequest(), false
	}
	return 0, false
}

// estimateCurrentRequest estimates the request the loop would send now:
// the system blocks, the stored conversation and the tool definitions of
// a normal turn. The trailing per-call block is left out; it is bounded
// elsewhere and the estimate is a guard, not a measurement.
func (l *Loop) estimateCurrentRequest() int {
	return provider.EstimateRequestTokens(provider.Request{
		System:       l.systemPrompt,
		SystemBlocks: l.systemBlocks,
		Messages:     l.messages,
		Tools:        l.toolDefinitions(false),
	})
}

// compactIfNeeded summarizes the head of the conversation when the context
// is full.
//
// The size of the context is anchored to the provider measurement when one
// exists, with the messages appended since that measurement estimated on
// top; a provider that reports no usage falls back to the full-request
// estimate once it has been seen to report none. The compaction happens
// before the next call, so the model never receives a request that does
// not fit.
//
// The summary is a call of its own. It cannot use a tool, and it does not
// enter the conversation as an assistant turn: it is a record, not a turn.
//
// It reports whether the conversation was compacted on this call, so the
// caller skips the pruning of the same iteration: the context measurement
// is the one from before the compaction.
func (l *Loop) compactIfNeeded(ctx context.Context, model string, window int) (bool, error) {
	l.usage.mu.Lock()
	lastCompaction := l.usage.lastCompaction
	tripped := l.usage.breakerTripped
	since := l.usage.responsesSinceCompaction
	l.usage.mu.Unlock()

	if window <= 0 {
		return false, nil
	}
	effective, measuredPresent := l.effectiveContextTokens()
	if effective <= 0 {
		return false, nil
	}

	// The circuit breaker stops auto-compaction, not the session: the
	// run continues uncompacted and the user is told what filled the
	// window, once. A manual /compact still works and resets it.
	if tripped {
		l.usage.mu.Lock()
		noticed := l.usage.breakerNoticed
		l.usage.breakerNoticed = true
		l.usage.mu.Unlock()
		if !noticed {
			l.notice("auto-compaction stopped by its circuit breaker:\n" + l.ContextBreakdown())
		}
		return false, nil
	}

	// A compacted conversation with no baseline yet — restored right after
	// a compaction, or compacted before any usage was measured — takes its
	// baseline from the first measurement and does not compact on that
	// iteration. Without this the first measured call of a resumed session
	// above the threshold would summarize the summary.
	if lastCompaction < 0 {
		l.usage.mu.Lock()
		l.usage.lastCompaction = effective
		l.usage.mu.Unlock()
		return false, nil
	}

	ceiling := compactionCeiling(window, l.threshold)
	if effective < ceiling {
		return false, nil
	}

	// A session that was just compacted starts over with a small
	// context. Compacting again before the context grew would replace
	// the summary with a summary of the summary. A measured context
	// that does not fit the window at all is the exception: it compacts
	// now, growth or not, because the alternative is a rejected call.
	// An estimate-only context gets no exception: the estimate cannot
	// tell a refill from the tail a compaction just kept, so it waits
	// for real growth and lets the reactive overflow path catch a
	// request that truly does not fit.
	if effective < window || !measuredPresent {
		if lastCompaction > 0 && effective < lastCompaction+l.minGrowth {
			return false, nil
		}
		l.usage.mu.Lock()
		noGrowth := l.usage.contextTokens == 0 && l.growthSinceAnchorLocked() < l.minGrowth
		l.usage.mu.Unlock()
		if lastCompaction > 0 && noGrowth {
			return false, nil
		}
	}

	// A refill to the ceiling within three model responses of the last
	// compaction counts toward the death-spiral guard; a slow refill
	// resets the count.
	rapidBefore := 0
	countedRapid := false
	if lastCompaction > 0 {
		l.usage.mu.Lock()
		rapidBefore = l.usage.rapidRefills
		if since > 0 && since <= 3 {
			l.usage.rapidRefills++
			countedRapid = true
			rapid := l.usage.rapidRefills
			l.usage.mu.Unlock()
			if rapid >= 3 {
				l.tripBreaker()
				l.notice("auto-compaction stopped by its circuit breaker:\n" + l.ContextBreakdown())
				return false, nil
			}
		} else {
			l.usage.rapidRefills = 0
			l.usage.mu.Unlock()
		}
	}

	replaced, _, err := l.compactNow(ctx, model, "auto", "")
	if errors.Is(err, errCompactionSkipped) {
		// A hook refusal is not a refill: no compaction happened, so
		// the rapid count this trigger charged is handed back.
		if countedRapid {
			l.usage.mu.Lock()
			l.usage.rapidRefills = rapidBefore
			l.usage.mu.Unlock()
		}
		l.notice(err.Error())
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return replaced > 0, nil
}

// growthSinceAnchorLocked estimates the messages appended since the last
// anchor (measurement, restore or compaction). The caller holds usage.mu
// for the anchor; l.messages itself is guarded by the loop's running
// slot, which every caller here holds.
func (l *Loop) growthSinceAnchorLocked() int {
	if l.usage.anchor < 0 || l.usage.anchor >= len(l.messages) {
		return 0
	}
	return provider.EstimateMessagesTokens(l.messages[l.usage.anchor:])
}

// Compact summarizes the head of the conversation now, whether or not the
// context has reached the compaction threshold.
//
// It is the manual /compact path: the caller learns how many messages were
// summarized and how many were kept. A conversation that is no longer than
// the kept tail reports (0, len, nil) and does not call the summarizer. A
// refusal of a PreCompact hook of the user or of the project is returned as
// ErrCompactionSkipped.
func (l *Loop) Compact(ctx context.Context) (replaced, kept int, err error) {
	return l.CompactWithFocus(ctx, "")
}

// CompactWithFocus is Compact with a focus instruction for the summary:
// the words after /compact, preserved above everything else in the
// summary. It carries the same running-slot guard as Compact.
func (l *Loop) CompactWithFocus(ctx context.Context, focus string) (replaced, kept int, err error) {
	if l.delegated {
		return 0, 0, fmt.Errorf("compaction is not available inside a subagent")
	}
	if !l.running.CompareAndSwap(false, true) {
		return 0, 0, errLoopBusy
	}
	defer l.running.Store(false)
	return l.compactManual(ctx, focus)
}

// compactManual runs a manual compaction. The caller holds the running slot
// of the loop: CompactWithFocus acquired it, and the /compact fallback of
// Run already owns it because Run holds the slot for the whole turn.
func (l *Loop) compactManual(ctx context.Context, focus string) (replaced, kept int, err error) {
	if l.delegated {
		return 0, 0, fmt.Errorf("compaction is not available inside a subagent")
	}

	replaced, kept, err = l.compactNow(ctx, l.model, "manual", focus)
	if errors.Is(err, errCompactionSkipped) {
		return 0, kept, fmt.Errorf("%w: %s", ErrCompactionSkipped, skippedDetail(err))
	}
	return replaced, kept, err
}

// compactNow summarizes the head of the conversation. The trigger reaches
// the PreCompact and PostCompact hooks ("auto" for the threshold gate,
// "manual" for /compact).
//
// The summary is a call of its own. It cannot use a tool, and it does not
// enter the conversation as an assistant turn: it is a record, not a turn.
func (l *Loop) compactNow(ctx context.Context, model, trigger, focus string) (replaced, kept int, err error) {
	split := l.splitPoint()
	if split <= 0 {
		// There is nothing to summarize: the conversation is shorter
		// than the tail that is kept.
		return 0, len(l.messages), nil
	}

	// The PreCompact hooks may skip this compaction: a refusal of the
	// user or of the project leaves the conversation uncompacted. A
	// plugin may not refuse it.
	pre := l.fireRequest(ctx, hooks.Request{Event: hooks.EventPreCompact, Trigger: trigger})
	if refusal, canceled := blockRefusalOrCancel(ctx, pre); canceled != nil {
		return 0, len(l.messages), canceled
	} else if refusal != nil {
		return 0, len(l.messages), fmt.Errorf("%w: the PreCompact hook of %s refused it: %s",
			errCompactionSkipped, refusal.Hook.Describe(), reason(*refusal))
	}
	if plugin := pluginOutcome(pre); plugin != nil {
		l.notice(fmt.Sprintf(
			"the PreCompact hook of the plugin %q refused compaction, but a plugin may not refuse it: %s",
			plugin.Hook.Plugin, reason(*plugin)))
	}

	if l.provider == nil {
		return 0, len(l.messages), fmt.Errorf("agent: no provider configured")
	}

	summary, usage, err := l.summarize(ctx, l.messages[:split], model, focus)
	if err != nil {
		// The summary attempts were paid for even though they failed:
		// retries can burn several calls, and the spend of the session
		// is the sum of every call, the summarization call included.
		l.usage.mu.Lock()
		l.addUsageLocked(usage)
		l.addModelUsageLocked(l.qualifiedModel(model), usage)
		l.usage.mu.Unlock()
		// A skipped compaction is a refusal, not a failure; every
		// other failure counts toward the circuit breaker.
		if !errors.Is(err, errCompactionSkipped) {
			l.recordCompactionFailure()
		}
		return 0, len(l.messages), err
	}

	l.usage.mu.Lock()
	l.addUsageLocked(usage)
	l.addModelUsageLocked(l.qualifiedModel(model), usage)
	l.usage.mu.Unlock()

	text := fmt.Sprintf(compactionFraming, neutraliseSummaryTags(summary))
	l.messages = append([]provider.Message{{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: text}},
	}}, l.messages[split:]...)

	kept = len(l.messages) - 1
	// The summary replaced the head of the conversation, so the
	// measurement belongs to the conversation that is gone. Clearing it
	// keeps pruning and the automatic compaction off until the next call
	// reports the size of the new context, the same way the transcript
	// reports zero measured tokens after a compaction event. The growth
	// baseline is the pre-compaction measurement, or -1 when none was
	// measured yet: compactIfNeeded then establishes it on the first
	// measurement instead of treating zero as a real baseline.
	l.usage.mu.Lock()
	baseline := l.usage.contextTokens
	if baseline == 0 {
		l.usage.lastCompaction = -1
	} else {
		l.usage.lastCompaction = baseline
	}
	l.usage.contextTokens = 0
	l.usage.anchor = len(l.messages)
	l.usage.mu.Unlock()
	l.recordCompactionSuccess()
	if trigger == "manual" {
		// A compaction the user asked for by hand is a deliberate
		// intervention: it clears the rapid-refill memory the breaker
		// trips on, which a successful automatic compaction must not.
		l.usage.mu.Lock()
		l.usage.rapidRefills = 0
		l.usage.mu.Unlock()
	}
	l.state.compacted = true

	if err := l.record(session.Event{
		Type: session.EventCompaction,
		Compaction: &session.CompactionInfo{
			Summary:  text,
			Replaced: split,
			Kept:     kept,
			Usage: &session.Usage{
				Input:         usage.TotalInputTokens(),
				Output:        usage.OutputTokens,
				CacheRead:     usage.CacheReadTokens,
				CacheCreation: usage.CacheCreationTokens,
				Model:         l.qualifiedModel(model),
			},
		},
	}); err != nil {
		return 0, kept, err
	}

	if sink, ok := l.sink.(CompactionSink); ok {
		sink.Compacted(split, kept)
	}

	// The head of the conversation held the playbooks that were injected
	// into it. The factories give every live run its body again on the
	// next call, because the summary kept the work and not the steps.
	if l.factories != nil && !l.delegated {
		l.factories.MarkCompacted()
	}

	// The PostCompact hooks hear that the conversation was summarized.
	// The event is informational: its failures are reported and never
	// fail the run.
	l.fireRequest(ctx, hooks.Request{Event: hooks.EventPostCompact, Trigger: trigger})

	return split, kept, nil
}

// ParseCompactCommand reports whether a message is a /compact command and
// returns the arguments that follow it — the focus instruction. It is
// shared with the interface so the command is parsed in one place.
func ParseCompactCommand(text string) (string, bool) {
	name, args, ok := skills.ParseCommand(text)
	if !ok || name != "compact" {
		return "", false
	}
	return args, true
}

// splitPoint returns the index of the first message that is kept.
//
// The tail must not start with the result of a tool: the call that
// produced it would be in the head, and a result without its call is a
// request the API rejects. A tail that starts with an assistant message
// is fine: the results of its tool calls follow it. The latest typed user
// prompt is never summarized away: a split that would leave it in the
// head is pulled back to it.
func (l *Loop) splitPoint() int {
	if len(l.messages) == 0 {
		return 0
	}

	var keepFrom int
	if l.keepTail > 0 {
		keepFrom = len(l.messages) - l.keepTail
	} else {
		keepFrom = l.tokenTailStart()
	}
	if keepFrom < 0 {
		keepFrom = 0
	}
	if keepFrom > len(l.messages) {
		keepFrom = len(l.messages)
	}

	if idx := latestTypedUserIndex(l.messages); idx >= 0 && keepFrom > idx {
		keepFrom = idx
	}
	for keepFrom > 0 && startsWithToolResult(l.messages[keepFrom]) {
		keepFrom--
	}
	return keepFrom
}

// tokenTailStart walks backwards accumulating estimated tokens until the
// tail budget is spent. The newest message is always kept, however large
// it is: a tail that starts after it would summarize away the very
// exchange being answered.
func (l *Loop) tokenTailStart() int {
	budget := l.keepTailTokens
	if budget <= 0 {
		budget = DefaultKeepTailTokens
	}
	// The tail budget is also bounded by the window: a 20,000-token tail
	// in an 8,000-token (overridden) window would keep everything and
	// compaction could never fire. A quarter of the ceiling is the
	// largest tail the window can afford to keep verbatim.
	if window := l.compactionWindowFor(l.model, l.contextWindow); window > 0 {
		if scaled := compactionCeiling(window, l.threshold) / 4; scaled > 0 && scaled < budget {
			budget = scaled
		}
	}
	start := len(l.messages)
	total := 0
	for i := len(l.messages) - 1; i >= 0; i-- {
		tokens := provider.EstimateMessageTokens(l.messages[i])
		if start < len(l.messages) && total+tokens > budget {
			break
		}
		total += tokens
		start = i
	}
	return start
}

// startsWithToolResult reports whether a message opens with a tool result
// (or is one): the role the loop feeds results back in, or a user message
// carrying tool_result blocks. A tail may not start with either.
func startsWithToolResult(msg provider.Message) bool {
	if msg.Role == provider.RoleTool {
		return true
	}
	if msg.Role == provider.RoleAssistant {
		return false
	}
	for _, c := range msg.Content {
		if c.Type == provider.BlockToolResult {
			return true
		}
	}
	return false
}

// latestTypedUserIndex is the index of the latest typed user prompt that
// has not been answered yet: a user message carrying typed text (not a
// tool result, not a compaction summary) with no assistant message after
// it. A prompt an assistant already answered is part of a completed
// exchange and may be summarized like any other history.
func latestTypedUserIndex(messages []provider.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role == provider.RoleAssistant {
			// An assistant answer after the newest typed prompt means
			// that prompt was answered; older prompts were answered
			// earlier still.
			return -1
		}
		if msg.Role != provider.RoleUser || isCompactionSummary(msg) {
			continue
		}
		for _, c := range msg.Content {
			if c.Type == provider.BlockText && strings.TrimSpace(c.Text) != "" {
				return i
			}
		}
	}
	return -1
}

// compactionHeadings are the headings the summary must carry, in order.
// The template asks for exactly these; the validation below holds the
// reply to them.
var compactionHeadings = []string{
	"Task",
	"Decisions",
	"Files",
	"Plan",
	"Open questions",
	"Verification",
	"Failed attempts",
	"User messages",
	"Errors",
	"Where work stopped",
}

// missingHeadings returns the required headings a summary does not carry
// as a `## <heading>` line.
func missingHeadings(summary string) []string {
	present := make(map[string]bool)
	for _, line := range strings.Split(summary, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			present[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "## ")))] = true
		}
	}
	var missing []string
	for _, heading := range compactionHeadings {
		if !present[strings.ToLower(heading)] {
			missing = append(missing, heading)
		}
	}
	return missing
}

// summarize asks the model to summarize the messages that are about to be
// dropped.
//
// The call is a fork of the parent's last request shape, by decision: the
// same system blocks and the same tool definitions, the conversation
// itself as the message prefix, and the compaction instruction appended
// last. Keeping the tool definitions identical is what lets the provider
// cache carry the conversation into the summary call instead of billing
// it again uncached; the price is a model that may answer with a tool
// call, and that price is bounded here, not in the loop: the summary call
// is a direct provider call, no tool it names is ever executed, only its
// text is read, and a reply that is only a tool call is malformed and
// earns the same single nudge retry as a reply with missing headings.
// Dropping the tools instead would break the cached prefix for every
// user of a tool-rich session to save at most one wasted reply.
//
// The summary does not enter the conversation as an assistant turn: it is
// a record, not a turn. When the head already begins with a compaction
// summary, the fork carries it as the first message and the instruction
// asks for an update: newer history wins, resolved items are dropped.
//
// The call goes to the model of the run: a run that a skill sent to
// another model is summarized by that model too, so the summary is written
// in the voice of the conversation it replaces.
func (l *Loop) summarize(ctx context.Context, messages []provider.Message, model, focus string) (string, provider.Usage, error) {
	system, err := prompt.Compaction(prompt.CompactionOptions{Template: l.compactionPrompt})
	if err != nil {
		return "", provider.Usage{}, err
	}

	var total provider.Usage
	conv := cloneMessages(messages)
	toolDefs := l.toolDefinitions(false)
	// Mirror buildRequest for a string-only loop: with no system blocks
	// the parent's prompt would otherwise vanish from the fork (the
	// blocks shadow System), breaking the same-prefix contract.
	parentBlocks := append([]provider.SystemBlock(nil), l.systemBlocks...)
	if len(parentBlocks) == 0 && l.systemPrompt != "" {
		parentBlocks = append(parentBlocks, provider.SystemBlock{Text: l.systemPrompt})
	}
	parentBlocks = append(parentBlocks, provider.SystemBlock{Text: system})
	blocks := parentBlocks

	prevReply := ""
	build := func(extra string) provider.Request {
		instruction := summaryInstruction(conv, focus)
		if extra != "" {
			instruction += "\n\n" + extra
		}
		msgs := cloneMessages(conv)
		// On the nudge retry the malformed reply itself rides along as
		// an assistant message, so "your previous summary" names
		// something the model can see.
		if extra != "" && prevReply != "" {
			msgs = append(msgs, provider.Message{
				Role:    provider.RoleAssistant,
				Content: []provider.Content{{Type: provider.BlockText, Text: prevReply}},
			})
		}
		msgs = append(msgs, provider.Message{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: instruction}},
		})
		return provider.Request{
			Model:        model,
			System:       system,
			SystemBlocks: blocks,
			Messages:     msgs,
			// Same definitions as a normal turn, deliberately: see the
			// doc comment. Nothing the summary call names is executed.
			Tools:     toolDefs,
			MaxTokens: summaryMaxTokens,
			// Thinking is off for the summary where the wire honors
			// the level; a provider that cannot send it sends nothing.
			Effort: "none",
		}
	}

	drops := 0
	nudged := false
	extra := ""
	for {
		resp, err := l.provider.Complete(ctx, build(extra))
		if resp != nil {
			total = addUsageValues(total, resp.Usage)
		}
		if err != nil {
			if isContextOverflowError(err) {
				if drops < summaryOverflowDrops {
					if shorter, ok := dropOldestGroup(conv); ok {
						conv = shorter
						drops++
						continue
					}
				}
				// The fork does not fit even shortened: fall back to
				// the rendered, clipped transcript, which is the old
				// shape and fits where the structured prefix cannot.
				summary, usage, ferr := l.summarizeRendered(ctx, messages, model, system)
				total = addUsageValues(total, usage)
				if ferr != nil {
					return "", total, fmt.Errorf("summarize the conversation: %w", ferr)
				}
				return summary, total, nil
			}
			return "", total, fmt.Errorf("summarize the conversation: %w", err)
		}
		if resp == nil {
			return "", total, fmt.Errorf("summarize the conversation: the model returned no summary")
		}

		summary := strings.TrimSpace(resp.Text())
		missing := missingHeadings(summary)
		if summary != "" && len(missing) == 0 {
			return summary, total, nil
		}
		if nudged {
			if summary == "" {
				return "", total, fmt.Errorf("summarize the conversation: the model returned no summary")
			}
			return "", total, fmt.Errorf("summarize the conversation: the summary is missing required headings: %s",
				strings.Join(missing, ", "))
		}
		nudged = true
		var reason string
		switch summary {
		case "":
			reason = "Your previous reply carried no summary text (it may have been only a tool call). Do not call tools."
		default:
			reason = fmt.Sprintf("Your previous summary was missing required headings: %s. Do not call tools.", strings.Join(missing, ", "))
		}
		extra = reason + " Rewrite the complete summary now, only the summary, under every required heading."
		prevReply = summary
	}
}

// summarizeRendered is the overflow fallback of summarize: the old shape,
// one user message holding the rendered transcript with its tool results
// clipped head-and-tail.
func (l *Loop) summarizeRendered(ctx context.Context, messages []provider.Message, model, system string) (string, provider.Usage, error) {
	resp, err := l.provider.Complete(ctx, provider.Request{
		Model:  model,
		System: system,
		Messages: []provider.Message{{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: renderConversation(messages)}},
		}},
		Tools:     nil,
		MaxTokens: summaryMaxTokens,
		Effort:    "none",
	})
	if err != nil {
		return "", provider.Usage{}, err
	}
	summary := strings.TrimSpace(resp.Text())
	if summary == "" {
		return "", resp.Usage, fmt.Errorf("the model returned no summary")
	}
	// Headings were validated on the fork path; the rendered fallback is
	// a last resort against an overflowing provider, and a summary that
	// exists beats a session that ends.
	return summary, resp.Usage, nil
}

// summaryInstruction is the closing instruction of the forked summary
// call: what to produce, what to preserve above all else when the user
// gave a /compact focus, and how to treat a previous summary at the head.
func summaryInstruction(conv []provider.Message, focus string) string {
	var b strings.Builder
	b.WriteString("Compact the conversation above into the summary the system prompt asks for. Output only the summary, under the required headings. Do not call any tools.")
	if len(conv) > 0 && isCompactionSummary(conv[0]) {
		b.WriteString("\nThe conversation begins with a previous <conversation_summary>: update that summary with what happened after it. Newer history wins where the two disagree, and items the newer history resolved are dropped.")
	}
	if focus = strings.TrimSpace(focus); focus != "" {
		b.WriteString("\nPreserve above all else, as the user asked with /compact: " +
			limit.Ellipsis(oneLine(session.Redact(focus)), summaryFocusMaxBytes))
	}
	return b.String()
}

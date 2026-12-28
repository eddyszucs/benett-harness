package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/hooks"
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

// DefaultCompactionThreshold is the fraction of the context window that
// triggers a compaction.
//
// Seventy percent leaves room for the answer of the model and for the
// messages that are added between two calls, so the window is never hit.
const DefaultCompactionThreshold = 0.7

// DefaultKeepTail is the number of messages that are kept verbatim after a
// compaction.
//
// The tail is the part of the conversation the model is working on: the
// request it is answering and the exchange it is in the middle of.
const DefaultKeepTail = 10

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

// compactIfNeeded summarizes the head of the conversation when the context
// is full.
//
// The size of the context is measured, not guessed: the provider reports
// the input size of every call, and that number is the size of the
// context. The compaction happens before the next call, so the model never
// receives a request that does not fit.
//
// The summary is a call of its own. It cannot use a tool, and it does not
// enter the conversation as an assistant message: it is a record, not a
// turn.
//
// It reports whether the conversation was compacted on this call, so the
// caller skips the pruning of the same iteration: the context measurement
// is the one from before the compaction.
func (l *Loop) compactIfNeeded(ctx context.Context, model string, window int) (bool, error) {
	l.usage.mu.Lock()
	contextTokens := l.usage.contextTokens
	lastCompaction := l.usage.lastCompaction
	l.usage.mu.Unlock()

	if window <= 0 || contextTokens <= 0 {
		return false, nil
	}

	// A compacted conversation with no baseline yet — restored right after
	// a compaction, or compacted before any usage was measured — takes its
	// baseline from the first measurement and does not compact on that
	// iteration. Without this the first measured call of a resumed session
	// above the threshold would summarize the summary.
	if lastCompaction < 0 {
		l.usage.mu.Lock()
		l.usage.lastCompaction = contextTokens
		l.usage.mu.Unlock()
		return false, nil
	}

	threshold := int(float64(window) * l.threshold)
	if contextTokens < threshold {
		return false, nil
	}

	// A session that was just compacted starts over with a small
	// context. Compacting again before the context grew would replace
	// the summary with a summary of the summary.
	if lastCompaction > 0 && contextTokens < lastCompaction+l.minGrowth {
		return false, nil
	}

	replaced, _, err := l.compactNow(ctx, model, "auto")
	if errors.Is(err, errCompactionSkipped) {
		l.notice(err.Error())
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return replaced > 0, nil
}

// Compact summarizes the head of the conversation now, whether or not the
// context has reached the compaction threshold.
//
// It is the manual /compact path: the caller learns how many messages were
// summarized and how many were kept. A conversation that is no longer than
// the kept tail reports (0, len, nil) and does not call the summarizer. A
// refusal of a PreCompact hook of the user or of the project is returned as
// ErrCompactionSkipped.
//
// A turn in flight holds the running slot of the loop, and a manual
// compaction that arrives while it runs gets errLoopBusy: two writers never
// touch the conversation at once.
func (l *Loop) Compact(ctx context.Context) (replaced, kept int, err error) {
	if l.delegated {
		return 0, 0, fmt.Errorf("compaction is not available inside a subagent")
	}
	if !l.running.CompareAndSwap(false, true) {
		return 0, 0, errLoopBusy
	}
	defer l.running.Store(false)
	return l.compactManual(ctx)
}

// compactManual runs a manual compaction. The caller holds the running slot
// of the loop: Compact acquired it, and the /compact fallback of Run already
// owns it because Run holds the slot for the whole turn.
func (l *Loop) compactManual(ctx context.Context) (replaced, kept int, err error) {
	if l.delegated {
		return 0, 0, fmt.Errorf("compaction is not available inside a subagent")
	}

	replaced, kept, err = l.compactNow(ctx, l.model, "manual")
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
// enter the conversation as an assistant message: it is a record, not a
// turn.
func (l *Loop) compactNow(ctx context.Context, model, trigger string) (replaced, kept int, err error) {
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

	summary, usage, err := l.summarize(ctx, l.messages[:split], model)
	if err != nil {
		return 0, len(l.messages), err
	}

	l.usage.mu.Lock()
	l.addUsageLocked(usage)
	l.addModelUsageLocked(l.qualifiedModel(model), usage)
	l.usage.mu.Unlock()

	text := fmt.Sprintf(compactionFraming, summary)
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
	l.usage.mu.Unlock()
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
// returns the arguments that follow it. It is shared with the interface so
// the command is parsed in one place.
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
// is fine: the results of its tool calls follow it.
//
// The tail is at least keepTail messages long, and it is shortened when
// the boundary falls inside a run of tool results.
func (l *Loop) splitPoint() int {
	keepFrom := len(l.messages) - l.keepTail
	if keepFrom < 0 {
		keepFrom = 0
	}

	for i := keepFrom; i > 0; i-- {
		if l.messages[i].Role != provider.RoleTool {
			return i
		}
	}
	return 0
}

// summarize asks the model to summarize the messages that are about to be
// dropped.
//
// The call carries no tools, so the summarizer cannot do anything but
// summarize, and its answer is a summary and not a tool call that would
// have to be answered.
//
// The call goes to the model of the run: a run that a skill sent to
// another model is summarized by that model too, so the summary is written
// in the voice of the conversation it replaces.
func (l *Loop) summarize(ctx context.Context, messages []provider.Message, model string) (string, provider.Usage, error) {
	system, err := prompt.Compaction(prompt.CompactionOptions{Template: l.compactionPrompt})
	if err != nil {
		return "", provider.Usage{}, err
	}

	resp, err := l.provider.Complete(ctx, provider.Request{
		Model:  model,
		System: system,
		Messages: []provider.Message{{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: renderConversation(messages)}},
		}},
		// No tools: a summarizer that may call a tool is a summarizer
		// that may leave the task half done.
		Tools: nil,
	})
	if err != nil {
		return "", provider.Usage{}, fmt.Errorf("summarize the conversation: %w", err)
	}

	summary := strings.TrimSpace(resp.Text())
	if summary == "" {
		return "", provider.Usage{}, fmt.Errorf("summarize the conversation: the model returned no summary")
	}

	return summary, resp.Usage, nil
}

// renderConversation writes a conversation as text.
//
// It is what the summarizer reads: the messages with their roles, so the
// model can tell what the human asked from what the tools said.
func renderConversation(messages []provider.Message) string {
	var b strings.Builder

	for _, msg := range messages {
		switch msg.Role {
		case provider.RoleUser:
			b.WriteString("## user\n")
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					b.WriteString(c.Text)
					b.WriteString("\n")
				case provider.BlockImage:
					// The summarizer reads text: an image enters the
					// summary as the placeholder the transcript keeps,
					// not as bytes on its way to a text-only model.
					b.WriteString(imagePlaceholder(c))
					b.WriteString("\n")
				}
			}

		case provider.RoleAssistant:
			b.WriteString("## assistant\n")
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					b.WriteString(c.Text)
					b.WriteString("\n")
				case provider.BlockToolUse:
					fmt.Fprintf(&b, "called the tool %s with %v\n", c.Name, c.Input)
				}
			}

		case provider.RoleTool:
			b.WriteString("## tool\n")
			for _, c := range msg.Content {
				if c.Type == provider.BlockToolResult {
					b.WriteString(c.Text)
					b.WriteString("\n")
				}
			}
		}
	}

	return b.String()
}

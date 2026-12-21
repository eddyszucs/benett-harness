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

// compactionFraming is what wraps the summary of a compaction.
//
// The summary replaces the head of the conversation, and the model has to
// know that it is reading a record of what happened rather than a new
// instruction.
const compactionFraming = `<conversation_summary>
The conversation so far was compacted to make room in the context window.
What follows is the record of everything that happened before this point.

%s

Continue the task from here. The summary above is the record of the work
that was already done: do not start it over, and do not repeat the files
that were already touched.
</conversation_summary>`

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
func (l *Loop) compactIfNeeded(ctx context.Context, model string, window int) error {
	if window <= 0 || l.contextTokens <= 0 {
		return nil
	}

	threshold := int(float64(window) * l.threshold)
	if l.contextTokens < threshold {
		return nil
	}

	// A session that was just compacted starts over with a small
	// context. Compacting again before the context grew would replace
	// the summary with a summary of the summary.
	if l.lastCompaction > 0 && l.contextTokens < l.lastCompaction+l.minGrowth {
		return nil
	}

	_, _, err := l.compactNow(ctx, model, "auto")
	if errors.Is(err, errCompactionSkipped) {
		l.notice(err.Error())
		return nil
	}
	return err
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
	if refusal := blockRefusal(pre); refusal != nil {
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

	l.usageMu.Lock()
	l.usage.InputTokens += usage.TotalInputTokens()
	l.usage.OutputTokens += usage.OutputTokens
	l.addModelUsageLocked(l.qualifiedModel(model), usage)
	l.usageMu.Unlock()

	text := fmt.Sprintf(compactionFraming, summary)
	l.messages = append([]provider.Message{{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: text}},
	}}, l.messages[split:]...)

	kept = len(l.messages) - 1
	l.lastCompaction = l.contextTokens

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

// parseCompactCommand reports whether a message is a /compact command and
// returns the arguments that follow it.
func parseCompactCommand(text string) (string, bool) {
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

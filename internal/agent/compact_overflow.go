package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// This file is the reactive half of compaction: when a provider rejects a
// request for size anyway (the estimate and the measurement both lag one
// turn of tool results), the loop compacts and retries instead of ending
// the run, and a circuit breaker stops auto-compaction from spiraling
// when the window keeps refilling. It also renders the size breakdown the
// breaker and /context report, so a refill is diagnosed from components
// instead of blamed on a generic large file.

// overflowLadder are the fractions of the rejected request size the retry
// aims at, in order: shrink a little first, and only lose older history
// as far as the provider forces.
var overflowLadder = []float64{0.85, 0.7, 0.5, 0.35}

// isContextOverflowError reports whether a provider error says the request
// did not fit: a context-length rejection, a 413, or a media limit. The
// providers word it differently, so the match is on the phrases every
// known wording shares, matched case-insensitively.
func isContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, phrase := range []string{
		"context_length_exceeded",
		"context length",
		"context window",
		"prompt is too long",
		"input is too long",
		"too many tokens",
		"maximum context",
		"token limit",
		"request entity too large",
		"payload too large",
		"exceeds the maximum",
		"413",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	if strings.Contains(msg, "media") &&
		(strings.Contains(msg, "limit") || strings.Contains(msg, "too large") || strings.Contains(msg, "exceed")) {
		return true
	}
	if strings.Contains(msg, "too long") &&
		(strings.Contains(msg, "prompt") || strings.Contains(msg, "input") ||
			strings.Contains(msg, "request") || strings.Contains(msg, "context")) {
		return true
	}
	return false
}

// recordCompactionFailure counts one failed compaction toward the circuit
// breaker; three consecutive failures trip it.
func (l *Loop) recordCompactionFailure() {
	l.usage.mu.Lock()
	defer l.usage.mu.Unlock()
	l.usage.consecCompactionFailures++
	if l.usage.consecCompactionFailures >= 3 {
		l.usage.breakerTripped = true
	}
}

// recordCompactionSuccess resets the circuit breaker after a compaction
// that landed: failures, rapid refills and the response counter all start
// over.
func (l *Loop) recordCompactionSuccess() {
	l.usage.mu.Lock()
	defer l.usage.mu.Unlock()
	l.usage.consecCompactionFailures = 0
	l.usage.rapidRefills = 0
	l.usage.responsesSinceCompaction = 0
	l.usage.breakerTripped = false
	l.usage.breakerNoticed = false
}

// tripBreaker trips the circuit breaker (the rapid-refill path has already
// counted the refills that justify it).
func (l *Loop) tripBreaker() {
	l.usage.mu.Lock()
	defer l.usage.mu.Unlock()
	l.usage.breakerTripped = true
	l.usage.breakerNoticed = true
}

// compactAndRetryOverflow recovers a rejected request: one real
// compaction and retry, then the shrink ladder on a request copy. The
// newest exchange is never omitted. A ladder success is applied to the
// stored conversation as well, so what the model saw and what the loop
// keeps do not diverge. Total failure is a classified error carrying the
// size breakdown, and counts toward the circuit breaker.
func (l *Loop) compactAndRetryOverflow(ctx context.Context, req provider.Request, sink provider.EventSink, model string, window int, cause error) (*provider.Response, error) {
	l.usage.mu.Lock()
	tripped := l.usage.breakerTripped
	l.usage.mu.Unlock()
	if tripped {
		return nil, l.overflowError(req, window, "auto-compaction is stopped by its circuit breaker", cause)
	}

	// One compact-and-retry first: a real summary keeps the record the
	// shrink ladder can only drop.
	if replaced, _, err := l.compactNow(ctx, model, "auto", ""); err == nil && replaced > 0 {
		retry := req
		retry.Messages = withTrailing(l.messages, ephemeralTrailingText(req.Messages))
		resp, err := l.callWithSink(ctx, retry, sink)
		if err == nil {
			l.notice("the provider rejected the request as too large; compacted and retried")
			return resp, nil
		}
		if !isContextOverflowError(err) {
			return nil, err
		}
		req = retry
	}

	size := provider.EstimateRequestTokens(req)
	for _, fraction := range overflowLadder {
		target := int(float64(size) * fraction)
		retry := req
		retry.Messages = shrinkMessagesToFit(req.Messages, size, target)
		resp, err := l.callWithSink(ctx, retry, sink)
		if err == nil {
			l.notice("the provider rejected the request as too large; shrank the oldest history and retried")
			l.messages = stripTrailing(retry.Messages)
			l.usage.mu.Lock()
			l.usage.anchor = len(l.messages)
			l.usage.mu.Unlock()
			return resp, nil
		}
		if !isContextOverflowError(err) {
			return nil, err
		}
		cause = err
		size = provider.EstimateRequestTokens(retry)
	}

	l.recordCompactionFailure()
	return nil, l.overflowError(req, window, "the request does not fit even after compaction and shrinking", cause)
}

// overflowError is the classified failure of an unrecoverable overflow:
// what happened, the provider's own rejection wrapped for identity, and
// what the window is made of.
func (l *Loop) overflowError(req provider.Request, window int, what string, cause error) error {
	if cause != nil {
		return fmt.Errorf("agent: context overflow: %s: %w\n%s", what, cause, l.breakdownForRequest(req, window))
	}
	return fmt.Errorf("agent: context overflow: %s\n%s", what, l.breakdownForRequest(req, window))
}

// ephemeralTrailingText returns the ephemeral trailing block of a built
// request, so a rebuilt request after a compaction carries the same
// per-call text.
func ephemeralTrailingText(messages []provider.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		for _, c := range messages[i].Content {
			if c.Ephemeral {
				return strings.TrimPrefix(c.Text, "\n\n")
			}
		}
	}
	return ""
}

// stripTrailing removes the ephemeral trailing blocks a built request
// carries, leaving the stored conversation the request was built from
// (shrunk, when the ladder shrank it).
func stripTrailing(messages []provider.Message) []provider.Message {
	out := make([]provider.Message, 0, len(messages))
	for _, msg := range messages {
		content := make([]provider.Content, 0, len(msg.Content))
		for _, c := range msg.Content {
			if !c.Ephemeral {
				content = append(content, c)
			}
		}
		if len(content) > 0 {
			out = append(out, provider.Message{Role: msg.Role, Content: content})
		}
	}
	return out
}

// shrinkGroupStarts is groupStarts for a built request: a trailing
// ephemeral-only user message is per-call context, not a round group, so
// it never becomes the newest exchange by itself.
func shrinkGroupStarts(messages []provider.Message) []int {
	starts := []int{0}
	for i := 1; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role != provider.RoleUser || startsWithToolResult(msg) {
			continue
		}
		ephemeralOnly := true
		for _, c := range msg.Content {
			if !c.Ephemeral {
				ephemeralOnly = false
				break
			}
		}
		if !ephemeralOnly {
			starts = append(starts, i)
		}
	}
	return starts
}

// shrinkMessagesToFit drops the oldest round groups (whole, never
// splitting a tool_use from its tool_result) and then clips the oldest
// texts head-and-tail, until the estimated request fits the target. The
// newest group — the exchange being answered — is never omitted and
// never clipped.
func shrinkMessagesToFit(messages []provider.Message, size, target int) []provider.Message {
	out := cloneMessages(messages)
	overhead := size - provider.EstimateMessagesTokens(messages)
	msgTarget := target - overhead
	if msgTarget < 0 {
		msgTarget = 0
	}

	for provider.EstimateMessagesTokens(out) > msgTarget {
		starts := shrinkGroupStarts(out)
		if len(starts) < 2 {
			break
		}
		out = append([]provider.Message(nil), out[starts[1]:]...)
	}

	// Clipping, oldest first, halving one block at a time.
	for pass := 0; pass < 64 && provider.EstimateMessagesTokens(out) > msgTarget; pass++ {
		starts := shrinkGroupStarts(out)
		newest := len(out)
		if len(starts) > 0 {
			newest = starts[len(starts)-1]
		}
		clipped := false
		for i := 0; i < newest && !clipped; i++ {
			for j := range out[i].Content {
				c := &out[i].Content[j]
				if (c.Type == provider.BlockText || c.Type == provider.BlockToolResult) && len(c.Text) > 200 {
					c.Text = clipBlockHeadTail(c.Text, len(c.Text)/2)
					clipped = true
					break
				}
			}
		}
		if !clipped {
			break
		}
	}
	return out
}

// clipBlockHeadTail keeps the head and tail of a text, announcing the cut.
func clipBlockHeadTail(text string, max int) string {
	if len(text) <= max {
		return text
	}
	half := max / 2
	return limit.Prefix(text, half) + "\n… [clipped for context overflow] …\n" + limit.Suffix(text, half)
}

// ParseContextCommand reports whether a message is the /context breakdown
// command of the loop and returns its arguments. In the interactive
// interface /context is the context-window picker and never reaches the
// loop; this answers in --print and headless runs, and shares the parser
// shape with /compact.
func ParseContextCommand(text string) (string, bool) {
	name, args, ok := skills.ParseCommand(text)
	if !ok || name != "context" {
		return "", false
	}
	return args, true
}

// ContextBreakdown renders the estimated size of the next request by
// component, with the measurement and the ceiling beside it. It is what
// /context answers and what the circuit breaker reports when the window
// refills: system, tools, messages, and the largest tool results by name.
func (l *Loop) ContextBreakdown() string {
	window := l.compactionWindowFor(l.model, l.contextWindow)
	req := provider.Request{
		System:       l.systemPrompt,
		SystemBlocks: l.systemBlocks,
		Messages:     l.messages,
		Tools:        l.toolDefinitions(false),
	}
	return l.breakdownForRequest(req, window)
}

// breakdownForRequest renders one request's breakdown against a window.
func (l *Loop) breakdownForRequest(req provider.Request, window int) string {
	bd := provider.BreakdownRequest(req)
	names := make(map[string]string)
	for _, msg := range req.Messages {
		for _, c := range msg.Content {
			if c.Type == provider.BlockToolUse && c.ID != "" {
				names[c.ID] = c.Name
			}
		}
	}

	l.usage.mu.Lock()
	measured := l.usage.contextTokens
	failures := l.usage.consecCompactionFailures
	tripped := l.usage.breakerTripped
	l.usage.mu.Unlock()

	state := "ok"
	if tripped {
		state = "tripped (auto-compaction stopped)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "context breakdown: estimated %d tokens; measured %d; window %d; compaction ceiling %d\n",
		bd.Total, measured, window, compactionCeiling(window, l.threshold))
	fmt.Fprintf(&b, "system: %d tokens\n", bd.SystemTokens)
	fmt.Fprintf(&b, "tools: %d tokens (%d definitions)\n", bd.ToolTokens, len(req.Tools))
	fmt.Fprintf(&b, "messages: %d tokens (%d messages)\n", bd.MessageTokens, len(req.Messages))
	if len(bd.LargestToolResults) > 0 {
		b.WriteString("largest tool results:\n")
		for _, r := range bd.LargestToolResults {
			name := names[r.ToolUseID]
			if name == "" {
				name = "a tool"
			}
			name = limit.Ellipsis(oneLine(session.Redact(name)), 64)
			fmt.Fprintf(&b, "- %s: %d tokens\n", name, r.Tokens)
		}
	}
	fmt.Fprintf(&b, "compaction: %d consecutive failures; circuit breaker %s", failures, state)
	return b.String()
}

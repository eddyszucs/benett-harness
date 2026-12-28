package agent

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// call performs one model call, streaming when the provider supports it.
func (l *Loop) call(ctx context.Context, req provider.Request) (*provider.Response, error) {
	return l.callWithSink(ctx, req, l.sink)
}

// callWithSink is call with an explicit sink, so the wrap-up turn can
// suppress the tool events of a response whose tool calls are dropped.
func (l *Loop) callWithSink(ctx context.Context, req provider.Request, sink provider.EventSink) (*provider.Response, error) {
	if streamer, ok := l.provider.(provider.Streamer); ok && sink != nil {
		resp, err := streamer.Stream(ctx, req, sink)
		if err != nil {
			return nil, err
		}
		// The reasoning blocks are reported once the response arrived:
		// the stream client keeps the thinking deltas inside the opaque
		// block instead of streaming them, so the completed response is
		// the first time their text is whole. In a streamed answer the
		// text has already been shown, so the thinking lands after it in
		// v1; streaming the reasoning live is a later refinement.
		l.emitThinking(resp, sink)
		return resp, nil
	}

	resp, err := l.provider.Complete(ctx, req)
	if err != nil {
		return nil, err
	}

	// A provider that cannot stream still has to reach the sink, so the
	// TUI renders both paths the same way. The thinking blocks precede the
	// text in the content, and nothing has been emitted yet, so they go
	// first.
	if sink != nil {
		l.emitThinking(resp, sink)
		if text := resp.Text(); text != "" {
			sink.TextDelta(text)
		}
		for _, call := range resp.ToolCalls() {
			sink.ToolCallStarted(call.ID, call.Name)
			// A call whose arguments were truncated never completed its
			// argument stream: the streamed path also starts it and skips
			// the completed event.
			if call.InputError != "" {
				continue
			}
			sink.ToolCallCompleted(call.ID, call.Name, call.Input)
		}
		sink.TokenUsage(resp.Usage)
	}
	return resp, nil
}

// emitThinking reports the reasoning blocks of a response to a sink that
// displays them.
//
// The blocks are opaque on the provider contract: their JSON carries the
// type ("thinking" or "redacted_thinking") and, for a thinking block, the
// text. A block the provider redacted is reported as ThinkingRedacted: the
// user sees that the model reasoned without seeing what it said.
func (l *Loop) emitThinking(resp *provider.Response, sink provider.EventSink) {
	if resp == nil || sink == nil {
		return
	}
	thinkingSink, ok := sink.(ThinkingSink)
	if !ok {
		return
	}
	for _, block := range resp.Content {
		// A provider that carries its reasoning beside the opaque block
		// (the OpenAI-compatible format) reports it as the data of the
		// block, at the place the block has in the response.
		if block.ReasoningContent != "" {
			thinkingSink.ThinkingBlock(block.ReasoningContent)
		}
		if block.Type != provider.BlockOpaque {
			continue
		}
		var decoded struct {
			Type     string `json:"type"`
			Thinking string `json:"thinking"`
		}
		if err := json.Unmarshal(block.Raw, &decoded); err != nil {
			continue
		}
		switch decoded.Type {
		case "thinking":
			if strings.TrimSpace(decoded.Thinking) == "" {
				continue
			}
			thinkingSink.ThinkingBlock(decoded.Thinking)
		case "redacted_thinking":
			thinkingSink.ThinkingBlock(ThinkingRedacted)
		}
	}
}

// maxConcurrentTools bounds how many calls of one concurrent batch run at
// the same time.
const maxConcurrentTools = 10

// callSlot is one tool call of a response and the tool it resolved to.
type callSlot struct {
	idx     int
	call    provider.Content
	tool    tools.Tool
	hasTool bool
}

// callBatch is a group of calls that may run concurrently, or a single call
// that has to run alone.
type callBatch struct {
	concurrent bool
	slots      []callSlot
}

// pendingCall is a call of a batch waiting for the report phase: either
// approved for execution, or refused in the gate phase with the text of its
// refusal (immediate). Emitting a refusal's result in the report phase, with
// the rest of the batch, keeps the transcript and the result messages in call
// order.
type pendingCall struct {
	idx      int
	call     provider.Content
	hookCall provider.Content

	// immediate is the refusal text of a call the gate phase refused; the
	// empty string marks a call approved for execution.
	immediate string

	// immediateFailure says the refusal fires the PostToolUseFailure hook:
	// an unknown tool, a deferred tool not loaded and a validation failure
	// do, a PreToolUse refusal and a permission deny do not.
	immediateFailure bool

	// duplicateRefusal marks a call refused because the identical call has
	// already failed twice. The report phase leaves the stuck streak alone
	// for it, so a refusal never feeds the streak that caused it.
	duplicateRefusal bool

	// skipStuckObserve marks a refusal that must not feed the stuck-loop
	// streak either: a call whose arguments the provider truncated has
	// to be retried in smaller pieces, and that retry is not a repeated
	// failure of the same input.
	skipStuckObserve bool
}

package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// turnCapTool counts how often it ran.
type turnCapTool struct {
	name  string
	count int
}

// Name implements tools.Tool.
func (t *turnCapTool) Name() string { return t.name }

// Description implements tools.Tool.
func (t *turnCapTool) Description() string { return "a counting tool" }

// Schema implements tools.Tool.
func (t *turnCapTool) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements tools.Tool.
func (t *turnCapTool) Run(context.Context, map[string]any) (string, error) {
	t.count++
	return "tool output", nil
}

// turnCapScript builds the responses of a run that calls the tool until the
// final turn, where it answers with text.
func turnCapScript(cap int, finalText string) []*provider.Response {
	responses := make([]*provider.Response, 0, cap)
	for i := 0; i < cap-1; i++ {
		responses = append(responses, toolUseResponse(fmt.Sprintf("call-%d", i), "cap_tool", map[string]any{}))
	}
	responses = append(responses, finalResponse(finalText))
	return responses
}

// TestTurnCapWarnsThenWrapsUp pins the warning turns and the wrap-up turn.
//
// With a cap of 10 the warning starts at turn 8 (10*4/5): every turn from
// there to the one before the last carries the budget warning; the last
// turn disables the tools and asks for the status report.
func TestTurnCapWarnsThenWrapsUp(t *testing.T) {
	const maxTurns = 10
	prov := &scriptedProvider{responses: turnCapScript(maxTurns, "the final report")}
	tool := &turnCapTool{name: "cap_tool"}
	sink := &recordingSink{}

	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(tool),
		Permission:   allowAll{},
		SystemBlocks: []provider.SystemBlock{{Text: "BASE"}},
		Sink:         sink,
		MaxTurns:     maxTurns,
	})

	resp, err := loop.Run(context.Background(), "work until the cap")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "the final report" {
		t.Errorf("text = %q, want the final report", resp.Text())
	}
	if len(resp.ToolCalls()) != 0 {
		t.Errorf("tool calls = %v, want none in the final response", resp.ToolCalls())
	}
	if got := len(prov.requests); got != maxTurns {
		t.Fatalf("provider was called %d times, want %d", got, maxTurns)
	}

	for turn := 0; turn < 8; turn++ {
		req := prov.requests[turn]
		if strings.Contains(trailingTextOf(req), "Turn budget:") {
			t.Errorf("turn %d already carries the budget warning: %q", turn, trailingTextOf(req))
		}
		if !hasTool(req, "cap_tool") {
			t.Errorf("turn %d lost the tool before the wrap-up", turn)
		}
	}

	// The warning rides in the trailing per-call block; the system
	// prompt stays the session-stable base alone.
	warnReq := prov.requests[8]
	if warnReq.SystemText() != "BASE" {
		t.Errorf("turn 8 system prompt = %q, want the base alone, the warning is trailing", warnReq.SystemText())
	}
	if !strings.Contains(trailingTextOf(warnReq), "Turn budget:") {
		t.Errorf("turn 8 trailing block = %q, want the budget warning", trailingTextOf(warnReq))
	}
	if !strings.Contains(trailingTextOf(warnReq), "2 of 10 turns remaining") {
		t.Errorf("turn 8 trailing block = %q, want the remaining-turn warning", trailingTextOf(warnReq))
	}
	if !hasTool(warnReq, "cap_tool") {
		t.Error("the warning turn dropped the tool, want the tools kept until the final turn")
	}

	finalReq := prov.requests[9]
	if len(finalReq.Tools) != 0 {
		t.Errorf("final turn tools = %v, want none", finalReq.Tools)
	}
	if finalReq.WebSearch {
		t.Error("final turn carries the provider-side web search, want it off")
	}
	if finalReq.SystemText() != "BASE" {
		t.Errorf("final turn system prompt = %q, want the base alone, the wrap-up is trailing", finalReq.SystemText())
	}
	for _, want := range []string{"final turn", "tools are disabled", "status report", "done", "not done", "next step"} {
		if !strings.Contains(trailingTextOf(finalReq), want) {
			t.Errorf("final turn trailing block = %q, want it to mention %q", trailingTextOf(finalReq), want)
		}
	}

	if tool.count != 9 {
		t.Errorf("the tool ran %d times, want 9 (turns 0-8)", tool.count)
	}
	if len(sink.notices) != 1 {
		t.Fatalf("notices = %v, want one turn-limit notice", sink.notices)
	}
	const wantNotice = "turn limit reached (10 turns): returning the final status report"
	if sink.notices[0] != wantNotice {
		t.Errorf("notice = %q, want %q", sink.notices[0], wantNotice)
	}
}

// TestTurnCapSmallCapsWrapUp checks the small caps: the final turn is the
// only wrap-up turn, and no warning turn exists when the warning index falls
// on the final turn.
func TestTurnCapSmallCapsWrapUp(t *testing.T) {
	for _, maxTurns := range []int{1, 2, 3, 5} {
		t.Run(fmt.Sprintf("cap %d", maxTurns), func(t *testing.T) {
			finalText := fmt.Sprintf("report for cap %d", maxTurns)
			prov := &scriptedProvider{responses: turnCapScript(maxTurns, finalText)}
			tool := &turnCapTool{name: "cap_tool"}
			sink := &recordingSink{}

			loop := New(Options{
				Provider:   prov,
				Tools:      tools.NewRegistry(tool),
				Permission: allowAll{},
				Sink:       sink,
				MaxTurns:   maxTurns,
			})

			resp, err := loop.Run(context.Background(), "work")
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if resp.Text() != finalText {
				t.Errorf("text = %q, want %q", resp.Text(), finalText)
			}
			if got := len(prov.requests); got != maxTurns {
				t.Fatalf("provider was called %d times, want %d", got, maxTurns)
			}
			for turn := 0; turn < maxTurns-1; turn++ {
				if strings.Contains(trailingTextOf(prov.requests[turn]), "Turn budget:") {
					t.Errorf("turn %d carries a warning for cap %d, want none", turn, maxTurns)
				}
				if !hasTool(prov.requests[turn], "cap_tool") {
					t.Errorf("turn %d lost the tool before the final turn", turn)
				}
			}
			finalReq := prov.requests[maxTurns-1]
			if len(finalReq.Tools) != 0 {
				t.Errorf("final turn tools = %v, want none", finalReq.Tools)
			}
			if finalReq.WebSearch {
				t.Error("final turn carries the provider-side web search, want it off")
			}
			if !strings.Contains(trailingTextOf(finalReq), "final turn") {
				t.Errorf("final turn trailing block = %q, want the wrap-up block", trailingTextOf(finalReq))
			}
			if tool.count != maxTurns-1 {
				t.Errorf("the tool ran %d times, want %d", tool.count, maxTurns-1)
			}
			if len(sink.notices) != 1 || !strings.Contains(sink.notices[0], fmt.Sprintf("turn limit reached (%d turns)", maxTurns)) {
				t.Errorf("notices = %v, want one turn-limit notice for cap %d", sink.notices, maxTurns)
			}
		})
	}
}

// TestTurnCapFinalTurnDropsToolCalls checks the two shapes of a tool call
// on the final turn: alone it gives up without running anything, and mixed
// with text the text is the report and the call is dropped.
func TestTurnCapFinalTurnDropsToolCalls(t *testing.T) {
	t.Run("a tool call without text gives up", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			toolUseResponse("call-0", "cap_tool", map[string]any{}),
			toolUseResponse("call-1", "cap_tool", map[string]any{}),
		}}
		tool := &turnCapTool{name: "cap_tool"}
		sink := &recordingSink{}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: allowAll{},
			Sink:       sink,
			MaxTurns:   2,
		})

		_, err := loop.Run(context.Background(), "work")
		if err == nil {
			t.Fatal("Run returned no error although the final turn had no usable text")
		}
		if !strings.Contains(err.Error(), "gave up after 2 turns") {
			t.Errorf("error = %q, want the gave-up message of the cap", err)
		}
		if tool.count != 1 {
			t.Errorf("the tool ran %d times, want 1: the final turn must not run it", tool.count)
		}
		if len(prov.requests) != 2 {
			t.Fatalf("provider was called %d times, want 2", len(prov.requests))
		}
		if len(prov.requests[1].Tools) != 0 {
			t.Errorf("final turn tools = %v, want none", prov.requests[1].Tools)
		}
		if len(sink.notices) != 0 {
			t.Errorf("notices = %v, want none when the run gave up", sink.notices)
		}
	})

	t.Run("text mixed with a tool call returns the text", func(t *testing.T) {
		mixed := &provider.Response{
			Content: []provider.Content{
				{Type: provider.BlockToolUse, ID: "call-1", Name: "cap_tool", Input: map[string]any{}},
				{Type: provider.BlockText, Text: "final status report"},
			},
			StopReason: "tool_use",
		}
		prov := &scriptedProvider{responses: []*provider.Response{
			toolUseResponse("call-0", "cap_tool", map[string]any{}),
			mixed,
		}}
		tool := &turnCapTool{name: "cap_tool"}
		sink := &recordingSink{}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: allowAll{},
			Sink:       sink,
			MaxTurns:   2,
		})

		resp, err := loop.Run(context.Background(), "work")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if resp.Text() != "final status report" {
			t.Errorf("text = %q, want the final status report", resp.Text())
		}
		if resp.StopReason != "end_turn" {
			t.Errorf("stop reason = %q, want end_turn after the tool call was dropped", resp.StopReason)
		}
		if len(resp.ToolCalls()) != 0 {
			t.Errorf("tool calls = %v, want the call dropped from the response", resp.ToolCalls())
		}
		if tool.count != 1 {
			t.Errorf("the tool ran %d times, want 1: the final turn must not run it", tool.count)
		}

		// The tool call is dropped before the assistant message is
		// stored: the conversation has no half-answered call.
		messages := loop.Messages()
		last := messages[len(messages)-1]
		if last.Role != provider.RoleAssistant {
			t.Fatalf("last message role = %q, want assistant", last.Role)
		}
		for _, block := range last.Content {
			if block.Type == provider.BlockToolUse {
				t.Errorf("the stored assistant message carries the dropped tool call: %+v", last.Content)
			}
		}
		if len(sink.notices) != 1 || !strings.Contains(sink.notices[0], "turn limit reached (2 turns)") {
			t.Errorf("notices = %v, want one turn-limit notice", sink.notices)
		}
	})

	t.Run("an empty final response gives up", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			toolUseResponse("call-0", "cap_tool", map[string]any{}),
			{Content: nil, StopReason: "end_turn"},
		}}
		tool := &turnCapTool{name: "cap_tool"}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: allowAll{},
			MaxTurns:   2,
		})

		_, err := loop.Run(context.Background(), "work")
		if err == nil {
			t.Fatal("Run returned no error for an empty final response")
		}
		if !strings.Contains(err.Error(), "gave up after 2 turns") {
			t.Errorf("error = %q, want the gave-up message of the cap, not the empty-response error", err)
		}
	})

	t.Run("an opaque block with a tool call and no text leaves no assistant message", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			{
				Content: []provider.Content{
					{Type: provider.BlockOpaque, ReasoningContent: "thinking only"},
					{Type: provider.BlockToolUse, ID: "call-1", Name: "cap_tool", Input: map[string]any{}},
				},
				StopReason: "tool_use",
			},
		}}
		tool := &turnCapTool{name: "cap_tool"}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(tool),
			Permission: allowAll{},
			MaxTurns:   1,
		})

		_, err := loop.Run(context.Background(), "wrap up")
		if err == nil || !strings.Contains(err.Error(), "gave up after 1 turns") {
			t.Fatalf("error = %v, want the gave-up message of the cap", err)
		}
		if tool.count != 0 {
			t.Errorf("the tool ran %d times, want 0", tool.count)
		}
		messages := loop.Messages()
		if len(messages) != 1 || messages[0].Role != provider.RoleUser {
			t.Fatalf("messages = %+v, want only the user prompt", messages)
		}
		if len(prov.requests) != 1 {
			t.Errorf("provider was called %d times, want 1", len(prov.requests))
		}
	})

	t.Run("an opaque block beside text keeps the text as the report", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			{
				Content: []provider.Content{
					{Type: provider.BlockOpaque, ReasoningContent: "thought"},
					{Type: provider.BlockText, Text: "final report"},
				},
				StopReason: "end_turn",
			},
		}}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(),
			Permission: allowAll{},
			MaxTurns:   1,
		})

		resp, err := loop.Run(context.Background(), "wrap up")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if resp.Text() != "final report" {
			t.Errorf("text = %q, want final report", resp.Text())
		}
		messages := loop.Messages()
		if len(messages) != 2 {
			t.Fatalf("messages = %+v, want the user prompt and the assistant report", messages)
		}
		last := messages[len(messages)-1]
		var sawOpaque, sawText bool
		for _, block := range last.Content {
			if block.Type == provider.BlockOpaque {
				sawOpaque = true
			}
			if block.Type == provider.BlockText && block.Text == "final report" {
				sawText = true
			}
		}
		if !sawOpaque || !sawText {
			t.Errorf("stored content = %+v, want the opaque block beside the text", last.Content)
		}
	})

	t.Run("whitespace-only final text gives up", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{finalResponse("\n  ")}}
		loop := New(Options{
			Provider:   prov,
			Tools:      tools.NewRegistry(),
			Permission: allowAll{},
			MaxTurns:   1,
		})

		_, err := loop.Run(context.Background(), "wrap up")
		if err == nil || !strings.Contains(err.Error(), "gave up after 1 turns") {
			t.Fatalf("error = %v, want the gave-up message of the cap", err)
		}
		if messages := loop.Messages(); len(messages) != 1 {
			t.Errorf("messages = %+v, want only the user prompt", messages)
		}
	})
}

// TestTurnCapIsInheritedBySubagent checks that a child runs with the cap of
// its parent and wraps up with the same final turn.
func TestTurnCapIsInheritedBySubagent(t *testing.T) {
	agents := agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n")

	prov := &scriptedProvider{responses: []*provider.Response{
		taskToolResponse("call-parent", "reviewer", "do the job"),
		toolUseResponse("call-child", "cap_tool", map[string]any{}),
		finalResponse("child wrap-up report"),
		finalResponse("parent final report"),
	}}
	tool := &turnCapTool{name: "cap_tool"}
	sink := &recordingSink{}

	registry := tools.NewRegistry(tool)
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: allowAll{},
		Sink:       sink,
		Subagents:  agents,
		MaxTurns:   2,
	})
	if err := registry.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}

	resp, err := loop.Run(context.Background(), "delegate")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "parent final report" {
		t.Errorf("parent text = %q, want parent final report", resp.Text())
	}
	if got := len(prov.requests); got != 4 {
		t.Fatalf("provider was called %d times, want 4 (parent, child tool, child wrap-up, parent wrap-up)", got)
	}

	childFinal := prov.requests[2]
	if len(childFinal.Tools) != 0 {
		t.Errorf("child final turn tools = %v, want none: the child inherits the cap", childFinal.Tools)
	}
	if !strings.Contains(trailingTextOf(childFinal), "final turn") {
		t.Errorf("child final turn trailing block = %q, want the wrap-up block", trailingTextOf(childFinal))
	}

	parentFinal := prov.requests[3]
	if len(parentFinal.Tools) != 0 {
		t.Errorf("parent final turn tools = %v, want none", parentFinal.Tools)
	}
	found := false
	for _, msg := range parentFinal.Messages {
		if strings.Contains(msg.Text(), "child wrap-up report") {
			found = true
		}
		for _, block := range msg.Content {
			if block.Type == provider.BlockToolResult && strings.Contains(block.Text, "child wrap-up report") {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("parent final turn messages = %+v, want the child wrap-up result", parentFinal.Messages)
	}
	if tool.count != 1 {
		t.Errorf("the tool ran %d times, want 1 (the child's first turn)", tool.count)
	}
	if len(sink.notices) != 2 {
		t.Fatalf("notices = %v, want the turn-limit notice of the child and of the parent", sink.notices)
	}
	for i, notice := range sink.notices {
		if !strings.Contains(notice, "turn limit reached (2 turns)") {
			t.Errorf("notice %d = %q, want the turn-limit notice", i, notice)
		}
	}
}

// TestTurnCapKeepsSystemPromptOnWrapUp checks that a loop configured with
// the SystemPrompt string alone keeps it when the wrap-up block is added.
func TestTurnCapKeepsSystemPromptOnWrapUp(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-0", "cap_tool", map[string]any{}),
		finalResponse("wrap report"),
	}}
	tool := &turnCapTool{name: "cap_tool"}
	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(tool),
		Permission:   allowAll{},
		SystemPrompt: "ORIGINAL",
		MaxTurns:     2,
	})

	resp, err := loop.Run(context.Background(), "work")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "wrap report" {
		t.Errorf("text = %q, want wrap report", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Fatalf("provider was called %d times, want 2", len(prov.requests))
	}

	first := prov.requests[0]
	if len(first.SystemBlocks) != 0 || first.System != "ORIGINAL" {
		t.Errorf("normal turn system = %q / blocks = %v, want the System string alone",
			first.System, first.SystemBlocks)
	}

	final := prov.requests[1]
	if len(final.SystemBlocks) == 0 || final.SystemBlocks[0].Text != "ORIGINAL" {
		t.Errorf("final turn system blocks = %v, want the system prompt seeded as the first block", final.SystemBlocks)
	}
	if !strings.Contains(final.SystemText(), "ORIGINAL") {
		t.Errorf("final turn system text = %q, want ORIGINAL", final.SystemText())
	}
	if !strings.Contains(trailingTextOf(final), "final turn") {
		t.Errorf("final turn trailing block = %q, want the wrap-up text", trailingTextOf(final))
	}
}

// turnCapEventSink records every event and notice of a loop.
type turnCapEventSink struct {
	events  []string
	notices []string
}

// TextDelta implements provider.EventSink.
func (s *turnCapEventSink) TextDelta(text string) {
	s.events = append(s.events, "text:"+text)
}

// ToolCallStarted implements provider.EventSink.
func (s *turnCapEventSink) ToolCallStarted(id, name string) {
	s.events = append(s.events, "start:"+id+":"+name)
}

// ToolCallDelta implements provider.EventSink.
func (s *turnCapEventSink) ToolCallDelta(id, fragment string) {
	s.events = append(s.events, "delta:"+id+":"+fragment)
}

// ToolCallCompleted implements provider.EventSink.
func (s *turnCapEventSink) ToolCallCompleted(id, name string, args map[string]any) {
	s.events = append(s.events, "done:"+id+":"+name)
}

// ToolResult implements provider.EventSink.
func (s *turnCapEventSink) ToolResult(id, name, output string, isError bool) {
	s.events = append(s.events, "result:"+id)
}

// TokenUsage implements provider.EventSink.
func (s *turnCapEventSink) TokenUsage(usage provider.Usage) {
	s.events = append(s.events, fmt.Sprintf("usage:%d/%d", usage.InputTokens, usage.OutputTokens))
}

// Notice implements NoticeSink.
func (s *turnCapEventSink) Notice(text string) {
	s.notices = append(s.notices, text)
}

// turnCapStreamingProvider answers through Stream, emitting tool calls the
// way a streaming client does.
type turnCapStreamingProvider struct {
	responses []*provider.Response
	index     int
	requests  []provider.Request
}

var _ provider.Streamer = (*turnCapStreamingProvider)(nil)

// Name implements provider.Provider.
func (p *turnCapStreamingProvider) Name() string { return "cap-stream" }

// Complete implements provider.Provider.
func (p *turnCapStreamingProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	return nil, errors.New("the streaming provider must be streamed")
}

// Stream implements provider.Streamer.
func (p *turnCapStreamingProvider) Stream(_ context.Context, req provider.Request, sink provider.EventSink) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if p.index >= len(p.responses) {
		return nil, errors.New("turnCapStreamingProvider: no scripted response left")
	}
	resp := p.responses[p.index]
	p.index++
	if text := resp.Text(); text != "" {
		sink.TextDelta(text)
	}
	for _, call := range resp.ToolCalls() {
		sink.ToolCallStarted(call.ID, call.Name)
		sink.ToolCallDelta(call.ID, "{}")
		sink.ToolCallCompleted(call.ID, call.Name, call.Input)
	}
	sink.TokenUsage(resp.Usage)
	return resp, nil
}

// ContextWindow implements provider.Provider.
func (p *turnCapStreamingProvider) ContextWindow(string) int { return 1000 }

// TestFinalTurnSuppressesToolEventsOnTheSink checks that a tool call the
// model emits on the wrap-up turn never reaches the sink, while text and
// usage still do, and the response and transcript stay tool-call free.
func TestFinalTurnSuppressesToolEventsOnTheSink(t *testing.T) {
	final := &provider.Response{
		Content: []provider.Content{
			{Type: provider.BlockText, Text: "wrap report"},
			{Type: provider.BlockToolUse, ID: "call-1", Name: "cap_tool", Input: map[string]any{}},
		},
		StopReason: "tool_use",
		Usage:      provider.Usage{InputTokens: 5, OutputTokens: 2},
	}
	prov := &turnCapStreamingProvider{responses: []*provider.Response{final}}
	tool := &turnCapTool{name: "cap_tool"}
	sink := &turnCapEventSink{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: allowAll{},
		Sink:       sink,
		MaxTurns:   1,
	})

	resp, err := loop.Run(context.Background(), "wrap up")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "wrap report" {
		t.Errorf("text = %q, want wrap report", resp.Text())
	}
	if len(resp.ToolCalls()) != 0 {
		t.Errorf("tool calls = %v, want none in the final response", resp.ToolCalls())
	}
	if tool.count != 0 {
		t.Errorf("the tool ran %d times, want 0", tool.count)
	}

	sawText, sawUsage := false, false
	for _, event := range sink.events {
		switch {
		case event == "text:wrap report":
			sawText = true
		case event == "usage:5/2":
			sawUsage = true
		case strings.HasPrefix(event, "start:"), strings.HasPrefix(event, "delta:"), strings.HasPrefix(event, "done:"):
			t.Errorf("the final turn leaked a tool event to the sink: %q", event)
		}
	}
	if !sawText || !sawUsage {
		t.Errorf("sink events = %v, want the text and the usage", sink.events)
	}
	if len(sink.notices) != 1 {
		t.Errorf("notices = %v, want one turn-limit notice", sink.notices)
	}

	messages := loop.Messages()
	last := messages[len(messages)-1]
	if last.Role != provider.RoleAssistant || last.Text() != "wrap report" {
		t.Fatalf("last message = %+v, want the assistant report", last)
	}
	for _, block := range last.Content {
		if block.Type == provider.BlockToolUse {
			t.Errorf("the stored assistant message carries the dropped tool call: %+v", last.Content)
		}
	}
}

var _ tools.Tool = (*turnCapTool)(nil)

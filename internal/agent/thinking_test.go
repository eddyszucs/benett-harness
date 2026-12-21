package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// eventRecord is one call of the recording sink.
type eventRecord struct {
	kind string
	text string
}

// thinkingSink records text and reasoning events in order.
type thinkingSink struct {
	record []eventRecord
}

func (s *thinkingSink) TextDelta(text string) {
	s.record = append(s.record, eventRecord{kind: "text", text: text})
}

// ToolCallStarted implements provider.EventSink.
func (s *thinkingSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *thinkingSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *thinkingSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *thinkingSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *thinkingSink) TokenUsage(provider.Usage) {}

// ThinkingBlock implements ThinkingSink.
func (s *thinkingSink) ThinkingBlock(text string) {
	s.record = append(s.record, eventRecord{kind: "thinking", text: text})
}

var _ ThinkingSink = (*thinkingSink)(nil)

// thinkingResponse carries a thinking block, an answer, a redacted block and
// an opaque block that is neither.
func thinkingResponse() *provider.Response {
	return &provider.Response{
		Model: "fake",
		Content: []provider.Content{
			{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"thinking","thinking":"the reasoning","signature":"sig"}`)},
			{Type: provider.BlockText, Text: "the answer"},
			{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"redacted_thinking","data":"opaque"}`)},
			{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"other","value":"x"}`)},
		},
		StopReason: "end_turn",
	}
}

// thinkingStreamingProvider emits its text through the sink and returns a
// full response, the way the streaming clients do.
type thinkingStreamingProvider struct {
	fakeProvider
	resp *provider.Response
}

func (p *thinkingStreamingProvider) Stream(_ context.Context, _ provider.Request, sink provider.EventSink) (*provider.Response, error) {
	sink.TextDelta("the answer")
	return p.resp, nil
}

func TestLoopEmitsThinkingBlocksOnComplete(t *testing.T) {
	sink := &thinkingSink{}
	l := New(Options{
		Provider: &fakeProvider{responses: []*provider.Response{thinkingResponse()}},
		Sink:     sink,
	})

	if _, err := l.call(context.Background(), provider.Request{}); err != nil {
		t.Fatalf("call: %v", err)
	}

	want := []eventRecord{
		{kind: "thinking", text: "the reasoning"},
		{kind: "thinking", text: ThinkingRedacted},
		{kind: "text", text: "the answer"},
	}
	if !reflect.DeepEqual(sink.record, want) {
		t.Fatalf("events = %#v, want %#v", sink.record, want)
	}
}

func TestLoopEmitsThinkingAfterStreamedText(t *testing.T) {
	sink := &thinkingSink{}
	p := &thinkingStreamingProvider{resp: thinkingResponse()}
	l := New(Options{Provider: p, Sink: sink})

	if _, err := l.call(context.Background(), provider.Request{}); err != nil {
		t.Fatalf("call: %v", err)
	}

	// The streamed text is already on screen when the response returns;
	// in v1 the reasoning blocks follow it (documented).
	want := []eventRecord{
		{kind: "text", text: "the answer"},
		{kind: "thinking", text: "the reasoning"},
		{kind: "thinking", text: ThinkingRedacted},
	}
	if !reflect.DeepEqual(sink.record, want) {
		t.Fatalf("events = %#v, want %#v", sink.record, want)
	}
}

func TestLoopIgnoresThinkingWithoutAThinkingSink(t *testing.T) {
	// recordingSink implements provider.EventSink and NoticeSink only.
	sink := &recordingSink{}
	l := New(Options{
		Provider: &fakeProvider{responses: []*provider.Response{thinkingResponse()}},
		Sink:     sink,
	})
	if _, err := l.call(context.Background(), provider.Request{}); err != nil {
		t.Fatalf("call: %v", err)
	}
}

// thinkingSubagentSink is a parent sink that reports the life of subagents
// and records thinking blocks.
type thinkingSubagentSink struct {
	thinkingSink
}

func (s *thinkingSubagentSink) SubagentStarted(string)                  {}
func (s *thinkingSubagentSink) SubagentActivity(string, string)         {}
func (s *thinkingSubagentSink) SubagentFinished(string, provider.Usage) {}
func (s *thinkingSubagentSink) SubagentFailed(string, error)            {}

func TestChildSinkForwardsThinking(t *testing.T) {
	parent := &thinkingSubagentSink{}
	child := &childSink{name: "reviewer", sink: parent}

	child.ThinkingBlock("the reasoning of the child")

	want := []eventRecord{{kind: "thinking", text: "the reasoning of the child"}}
	if !reflect.DeepEqual(parent.record, want) {
		t.Fatalf("events = %#v, want %#v", parent.record, want)
	}
}

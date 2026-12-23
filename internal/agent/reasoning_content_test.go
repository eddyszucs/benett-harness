package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// reasoningContentResponse carries reasoning as the data of an opaque block,
// beside the answer. The raw JSON has no thinking field, so the only way the
// reasoning is reported is the ReasoningContent field.
func reasoningContentResponse() *provider.Response {
	return &provider.Response{
		Model: "fake",
		Content: []provider.Content{
			{
				Type:             provider.BlockOpaque,
				Raw:              json.RawMessage(`{"type":"reasoning","summary":"the reasoning"}`),
				ReasoningContent: "the reasoning",
			},
			{Type: provider.BlockText, Text: "the answer"},
		},
		StopReason: "end_turn",
	}
}

func TestLoopEmitsReasoningContentOnComplete(t *testing.T) {
	sink := &thinkingSink{}
	l := New(Options{
		Provider: &fakeProvider{responses: []*provider.Response{reasoningContentResponse()}},
		Sink:     sink,
	})

	if _, err := l.call(context.Background(), provider.Request{}); err != nil {
		t.Fatalf("call: %v", err)
	}

	want := []eventRecord{
		{kind: "thinking", text: "the reasoning"},
		{kind: "text", text: "the answer"},
	}
	if !reflect.DeepEqual(sink.record, want) {
		t.Fatalf("events = %#v, want %#v", sink.record, want)
	}
}

func TestLoopEmitsReasoningContentAfterStreamedText(t *testing.T) {
	sink := &thinkingSink{}
	p := &thinkingStreamingProvider{resp: reasoningContentResponse()}
	l := New(Options{Provider: p, Sink: sink})

	if _, err := l.call(context.Background(), provider.Request{}); err != nil {
		t.Fatalf("call: %v", err)
	}

	want := []eventRecord{
		{kind: "text", text: "the answer"},
		{kind: "thinking", text: "the reasoning"},
	}
	if !reflect.DeepEqual(sink.record, want) {
		t.Fatalf("events = %#v, want %#v", sink.record, want)
	}
}

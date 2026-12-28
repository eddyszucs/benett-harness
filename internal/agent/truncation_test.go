package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// truncatedWriteResponse builds the response of a write_file call cut off by
// the provider's output cap.
func truncatedWriteResponse(id string) *provider.Response {
	return &provider.Response{
		Content: []provider.Content{{
			Type:       provider.BlockToolUse,
			ID:         id,
			Name:       "write_file",
			Input:      map[string]any{},
			InputError: provider.TruncatedToolArgumentsMessage("write_file", 3459, "max_tokens"),
		}},
		StopReason: "max_tokens",
	}
}

// eventSink records the tool-call lifecycle events of a call.
type eventSink struct {
	started   []string
	completed []string
}

func (s *eventSink) TextDelta(string) {}

func (s *eventSink) ToolCallStarted(id, name string) {
	s.started = append(s.started, id+":"+name)
}

func (s *eventSink) ToolCallDelta(string, string) {}

func (s *eventSink) ToolCallCompleted(id, name string, _ map[string]any) {
	s.completed = append(s.completed, id+":"+name)
}

func (s *eventSink) ToolResult(string, string, string, bool) {}

func (s *eventSink) TokenUsage(provider.Usage) {}

// TestNonStreamingCallSkipsCompletedForTruncatedToolCall pins that the
// non-streaming path mirrors the stream: a truncated call is started but
// never reported complete, while a complete call beside it is.
func TestNonStreamingCallSkipsCompletedForTruncatedToolCall(t *testing.T) {
	reply := &provider.Response{
		Content: []provider.Content{
			{
				Type:       provider.BlockToolUse,
				ID:         "call-trunc",
				Name:       "write_file",
				Input:      map[string]any{},
				InputError: provider.TruncatedToolArgumentsMessage("write_file", 3459, "max_tokens"),
			},
			{
				Type:  provider.BlockToolUse,
				ID:    "call-ok",
				Name:  "read_file",
				Input: map[string]any{"path": "a.txt"},
			},
		},
		StopReason: "max_tokens",
	}
	loop := New(Options{
		Provider: &fakeProvider{responses: []*provider.Response{reply}},
		Model:    "test-model",
	})
	sink := &eventSink{}
	if _, err := loop.callWithSink(context.Background(), provider.Request{Model: "test-model"}, sink); err != nil {
		t.Fatalf("callWithSink: %v", err)
	}

	wantStarted := []string{"call-trunc:write_file", "call-ok:read_file"}
	if strings.Join(sink.started, ",") != strings.Join(wantStarted, ",") {
		t.Errorf("started = %v, want %v", sink.started, wantStarted)
	}
	wantCompleted := []string{"call-ok:read_file"}
	if strings.Join(sink.completed, ",") != strings.Join(wantCompleted, ",") {
		t.Errorf("completed = %v, want %v", sink.completed, wantCompleted)
	}
}

// TestRunToolRefusesTruncatedArgumentsOutsideTheGate pins the defense in
// depth of runTool: a caller that reaches it with a truncated call is
// refused with the gate's refusal text and the tool does not run.
func TestRunToolRefusesTruncatedArgumentsOutsideTheGate(t *testing.T) {
	tool := &fakeTool{name: "write_file"}
	loop := New(Options{
		Tools: tools.NewRegistry(tool),
		Model: "test-model",
	})
	call := provider.Content{
		Type:       provider.BlockToolUse,
		ID:         "call-trunc",
		Name:       "write_file",
		Input:      map[string]any{},
		InputError: provider.TruncatedToolArgumentsMessage("write_file", 3459, "max_tokens"),
	}

	_, err := loop.runTool(context.Background(), call)
	if err == nil {
		t.Fatal("runTool returned no error for a truncated call")
	}
	for _, want := range []string{"truncated", "3459", "max_tokens", "the call did not run", "Split large content"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err.Error(), want)
		}
	}
	if tool.ran {
		t.Error("the truncated call ran the tool")
	}
}

func TestLoopRefusesATruncatedToolCallAndAcceptsTheRetry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")

	prov := &scriptedProvider{responses: []*provider.Response{
		truncatedWriteResponse("call-trunc"),
		toolUseResponse("call-1", "write_file", map[string]any{
			"path":    path,
			"content": "smaller content\n",
		}),
		finalResponse("written in smaller pieces"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tools.NewWriteFile()),
		Permission: allowAll{},
		Model:      "test-model",
	})

	resp, err := loop.Run(context.Background(), "write the file")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "written in smaller pieces" {
		t.Errorf("text = %q, want the final answer", resp.Text())
	}
	if len(prov.requests) != 3 {
		t.Fatalf("provider was called %d times, want 3", len(prov.requests))
	}

	result := lastToolResult(t, prov.requests[1])
	if result.ToolUseID != "call-trunc" {
		t.Errorf("tool result id = %q, want call-trunc", result.ToolUseID)
	}
	if !result.IsError {
		t.Error("the truncated call was not reported as an error")
	}
	for _, want := range []string{"truncated", "3459", "max_tokens", "the call did not run", "Split large content"} {
		if !strings.Contains(result.Text, want) {
			t.Errorf("tool result = %q, want it to contain %q", result.Text, want)
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the retried write did not run: %v", err)
	}
	if string(data) != "smaller content\n" {
		t.Errorf("file content = %q, want the retried write", data)
	}
}

func TestRepeatedTruncatedToolCallsEndAtTheTurnCap(t *testing.T) {
	tool := &fakeTool{name: "write_file"}
	prov := &scriptedProvider{responses: []*provider.Response{
		truncatedWriteResponse("call-0"),
		truncatedWriteResponse("call-1"),
		truncatedWriteResponse("call-2"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(tool),
		Permission: allowAll{},
		Model:      "test-model",
		MaxTurns:   3,
	})

	_, err := loop.Run(context.Background(), "write the file")
	if err == nil {
		t.Fatal("Run returned no error for repeated truncated calls")
	}
	if !strings.Contains(err.Error(), "gave up after 3 turns") {
		t.Errorf("error = %q, want the turn-cap error", err)
	}
	if len(prov.requests) != 3 {
		t.Errorf("provider was called %d times, want 3", len(prov.requests))
	}
	if tool.ran {
		t.Error("the truncated call ran the tool")
	}

	// Both refusals reach the model, neither turns into the stuck-loop
	// duplicate refusal or recovery: a truncated call is retried in
	// smaller pieces, not counted as the same failed call.
	finalReq := prov.requests[2]
	var results int
	for _, msg := range finalReq.Messages {
		if msg.Role == provider.RoleTool {
			for _, block := range msg.Content {
				if block.Type != provider.BlockToolResult {
					continue
				}
				results++
				if !strings.Contains(block.Text, "truncated") {
					t.Errorf("tool result = %q, want the truncation message", block.Text)
				}
				if strings.Contains(block.Text, "duplicate call refused") {
					t.Errorf("tool result = %q, want no duplicate refusal", block.Text)
				}
			}
		}
		if msg.Role == provider.RoleUser && strings.HasPrefix(msg.Text(), "Recovery:") {
			t.Errorf("the stuck-loop recovery was injected: %q", msg.Text())
		}
	}
	if results != 2 {
		t.Errorf("the final request carries %d tool results, want 2", results)
	}
}

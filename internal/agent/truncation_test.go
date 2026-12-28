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

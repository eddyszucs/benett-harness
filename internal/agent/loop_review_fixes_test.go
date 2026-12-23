package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestSetEffortIsProviderAware checks that the supported report of SetEffort
// uses the provider of the session, so a model name that collides across
// providers is judged by the right backend.
func TestSetEffortIsProviderAware(t *testing.T) {
	cases := []struct {
		name         string
		providerName string
		model        string
		supported    bool
	}{
		{name: "ollama qwen tag is not the qwen API", providerName: "ollama", model: "qwen3:8b", supported: false},
		{name: "deepseek provider with a gpt model", providerName: "deepseek", model: "gpt-5", supported: false},
		{name: "deepseek provider with a deepseek model", providerName: "deepseek", model: "deepseek-chat", supported: true},
		// With neither a provider nor a snapshot record the wire format is
		// unknown, so the sendability check is conservative.
		{name: "unknown provider and unknown format is not sendable", providerName: "", model: "claude-legacy-9", supported: false},
		// A known provider with a model absent from the snapshot keeps the
		// legacy family rule for its wire format.
		{name: "known provider falls back to the family", providerName: "anthropic", model: "claude-legacy-9", supported: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := New(Options{
				Provider:     &fakeProvider{},
				ProviderName: tc.providerName,
				Model:        tc.model,
			})
			supported, err := loop.SetEffort("high")
			if err != nil {
				t.Fatalf("SetEffort: %v", err)
			}
			if supported != tc.supported {
				t.Errorf("supported = %v, want %v", supported, tc.supported)
			}
		})
	}
}

// TestModelForHonorsContextOverride checks that a skill or command model
// override does not escape an explicit context-window override.
func TestModelForHonorsContextOverride(t *testing.T) {
	loop := New(Options{
		Provider:              &fakeProvider{},
		ProviderName:          "anthropic",
		Model:                 "claude-sonnet-4-5",
		ContextWindow:         200_000,
		ContextWindowOverride: 32_000,
		Windows:               modelWindows,
	})

	model, window, err := loop.modelFor(skills.Invocation{}, "claude-opus-4-1")
	if err != nil {
		t.Fatalf("modelFor: %v", err)
	}
	if model != "claude-opus-4-1" {
		t.Errorf("model = %q, want claude-opus-4-1", model)
	}
	if window != 32_000 {
		t.Errorf("window = %d, want the override 32000", window)
	}

	invocation := skills.Invocation{
		Command: true,
		Skill:   skills.Skill{Name: "big", Model: "claude-opus-4-1"},
	}
	_, window, err = loop.modelFor(invocation, "")
	if err != nil {
		t.Fatalf("modelFor skill: %v", err)
	}
	if window != 32_000 {
		t.Errorf("skill window = %d, want the override 32000", window)
	}
}

// TestClearContextOverrideFallsBackToBase checks the clear path of
// SetContextWindow: when the windows lookup has nothing for the current
// model, the last window resolved without an override is used, including one
// resolved while an override was active.
func TestClearContextOverrideFallsBackToBase(t *testing.T) {
	t.Run("base from options when no windows lookup", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			ProviderName:  "anthropic",
			Model:         "claude-sonnet-4-5",
			ContextWindow: 200_000,
		})
		if _, err := loop.SetContextWindow(32_000); err != nil {
			t.Fatalf("SetContextWindow(32000): %v", err)
		}
		effective, err := loop.SetContextWindow(0)
		if err != nil {
			t.Fatalf("SetContextWindow(0): %v", err)
		}
		if effective != 200_000 {
			t.Errorf("effective = %d, want the base 200000", effective)
		}
	})

	t.Run("base from options when override was set at construction", func(t *testing.T) {
		loop := New(Options{
			Provider:              &fakeProvider{},
			ProviderName:          "anthropic",
			Model:                 "claude-sonnet-4-5",
			ContextWindow:         200_000,
			ContextWindowOverride: 32_000,
		})
		effective, err := loop.SetContextWindow(0)
		if err != nil {
			t.Fatalf("SetContextWindow(0): %v", err)
		}
		if effective != 200_000 {
			t.Errorf("effective = %d, want the base 200000", effective)
		}
	})

	t.Run("base from windows when override was set at construction", func(t *testing.T) {
		calls := 0
		loop := New(Options{
			Provider:              &fakeProvider{},
			ProviderName:          "anthropic",
			Model:                 "claude-sonnet-4-5",
			ContextWindow:         200_000,
			ContextWindowOverride: 32_000,
			Windows: func(model string) int {
				calls++
				if calls == 1 {
					// The lookup resolves the model at construction; the
					// clear path gets nothing from it and falls back to
					// that base.
					return 180_000
				}
				return 0
			},
		})
		effective, err := loop.SetContextWindow(0)
		if err != nil {
			t.Fatalf("SetContextWindow(0): %v", err)
		}
		if effective != 180_000 {
			t.Errorf("effective = %d, want the base resolved at construction 180000", effective)
		}
	})

	t.Run("last resort keeps prior effective window", func(t *testing.T) {
		loop := New(Options{
			Provider:              &fakeProvider{},
			ProviderName:          "anthropic",
			Model:                 "claude-sonnet-4-5",
			ContextWindowOverride: 32_000,
		})
		effective, err := loop.SetContextWindow(0)
		if err != nil {
			t.Fatalf("SetContextWindow(0): %v", err)
		}
		if effective != 32_000 {
			t.Errorf("effective = %d, want the prior effective window 32000", effective)
		}
	})
}

// TestSetModelUnderOverrideRecordsNewBaseForClear checks that a model switch
// while an override is active refreshes the base window the new model resolves
// to, so clearing the override with a windows lookup that returns nothing
// falls back to that new base instead of the previous model's.
func TestSetModelUnderOverrideRecordsNewBaseForClear(t *testing.T) {
	calls := map[string]int{}
	loop := New(Options{
		Provider:              &fakeProvider{},
		ProviderName:          "anthropic",
		Model:                 "claude-sonnet-4-5",
		ContextWindow:         200_000,
		ContextWindowOverride: 32_000,
		Windows: func(model string) int {
			calls[model]++
			if calls[model] > 1 {
				return 0
			}
			if strings.Contains(model, "opus") {
				return 140_000
			}
			return 200_000
		},
	})

	_, window, err := loop.SetModel("claude-opus-4-1")
	if err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if window != 32_000 {
		t.Errorf("window = %d, want the override 32000", window)
	}

	effective, err := loop.SetContextWindow(0)
	if err != nil {
		t.Fatalf("SetContextWindow(0): %v", err)
	}
	if effective != 140_000 {
		t.Errorf("effective after clear = %d, want the new model base 140000", effective)
	}
}

// TestResumePreservesReasoningAndExtraContent checks that an assistant turn
// recorded by the loop rebuilds on resume with its reasoning block and its
// tool call extension object intact.
func TestResumePreservesReasoningAndExtraContent(t *testing.T) {
	store, writer := testStore(t)

	extra := json.RawMessage(`{"google":{"thought_signature":"sig-xyz"}}`)
	prov := &scriptedProvider{responses: []*provider.Response{
		{
			Content: []provider.Content{
				{
					Type:             provider.BlockOpaque,
					ReasoningContent: "thinking it through",
				},
				{Type: provider.BlockText, Text: "calling the tool"},
				{
					Type:         provider.BlockToolUse,
					ID:           "call-1",
					Name:         "fake_tool",
					Input:        map[string]any{"arg": "value"},
					ExtraContent: extra,
				},
			},
			StopReason: "tool_use",
		},
		finalResponse("done"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
		Permission: allowAll{},
		Recorder:   writer,
		Model:      "test-model",
	})
	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	transcript, err := store.Open(loopID(t, store))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	restored := transcript.Messages()

	var assistant *provider.Message
	for i := range restored {
		if restored[i].Role == provider.RoleAssistant && len(restored[i].Content) > 0 &&
			restored[i].Content[0].Type == provider.BlockOpaque {
			assistant = &restored[i]
			break
		}
	}
	if assistant == nil {
		t.Fatalf("the restored conversation has no assistant turn with its reasoning block: %+v", restored)
	}
	if got := assistant.Content[0].ReasoningContent; got != "thinking it through" {
		t.Errorf("reasoning block = %q, want %q", got, "thinking it through")
	}

	var sawCall bool
	for _, block := range assistant.Content {
		if block.Type != provider.BlockToolUse {
			continue
		}
		sawCall = true
		if block.ID != "call-1" {
			t.Errorf("tool call id = %q, want call-1", block.ID)
		}
		if got := string(block.ExtraContent); got != string(extra) {
			t.Errorf("tool call extra content = %s, want %s", got, extra)
		}
	}
	if !sawCall {
		t.Fatalf("the restored assistant turn carries no tool call: %+v", assistant.Content)
	}
}

// TestServerWebSearchHidesTheHarnessTool checks that the harness web_search
// tool is left out of the offered definitions exactly when the call carries
// the web search of the provider.
func TestServerWebSearchHidesTheHarnessTool(t *testing.T) {
	t.Run("server search offered hides the harness tool", func(t *testing.T) {
		prov := &searchingProvider{
			fakeProvider: fakeProvider{responses: []*provider.Response{textResponse("one")}},
			offers:       true,
		}
		registry := tools.NewRegistry(
			&fakeTool{name: "web_search"},
			&fakeTool{name: "fake_tool"},
		)
		loop := New(Options{
			Provider:   prov,
			Tools:      registry,
			Permission: fixedManager{decision: permission.Allow},
		})
		if _, err := loop.Run(context.Background(), "hi"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(prov.requests) != 1 {
			t.Fatalf("the loop made %d requests, want 1", len(prov.requests))
		}
		req := prov.requests[0]
		if !req.WebSearch {
			t.Fatal("the request does not carry the web search of the provider")
		}
		names := map[string]bool{}
		for _, def := range req.Tools {
			names[def.Name] = true
		}
		if names["web_search"] {
			t.Errorf("the request offers web_search alongside the server search: %v", req.Tools)
		}
		if !names["fake_tool"] {
			t.Errorf("the request dropped the ordinary tool: %v", req.Tools)
		}
	})

	t.Run("server search declined keeps the harness tool", func(t *testing.T) {
		prov := &searchingProvider{
			fakeProvider: fakeProvider{responses: []*provider.Response{textResponse("one")}},
			offers:       true,
		}
		registry := tools.NewRegistry(
			&fakeTool{name: "web_search"},
			&fakeTool{name: "fake_tool"},
		)
		loop := New(Options{
			Provider:   prov,
			Tools:      registry,
			Permission: fixedManager{decision: permission.Deny},
		})
		if _, err := loop.Run(context.Background(), "hi"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(prov.requests) != 1 {
			t.Fatalf("the loop made %d requests, want 1", len(prov.requests))
		}
		req := prov.requests[0]
		if req.WebSearch {
			t.Fatal("the request carries a server search the user declined")
		}
		names := map[string]bool{}
		for _, def := range req.Tools {
			names[def.Name] = true
		}
		if !names["web_search"] {
			t.Errorf("the request dropped the harness web_search when server search is off: %v", req.Tools)
		}
		if !names["fake_tool"] {
			t.Errorf("the request dropped the ordinary tool: %v", req.Tools)
		}
	})
}

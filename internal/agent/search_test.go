package agent

import (
	"context"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// searchingProvider is a provider that offers the web search on its own
// servers.
type searchingProvider struct {
	fakeProvider
	offers bool
}

// ServerWebSearch implements provider.WebSearcher.
func (p *searchingProvider) ServerWebSearch() bool {
	return p.offers
}

// searchRecordingManager records the calls the permission layer was asked about.
type searchRecordingManager struct {
	decision permission.Decision
	calls    []permission.ToolCall
	mode     permission.Mode
}

// Mode implements the mode seam the loop asks about.
func (m *searchRecordingManager) Mode() permission.Mode {
	if m.mode == "" {
		return permission.ModeDefault
	}
	return m.mode
}

func (m *searchRecordingManager) Decide(_ context.Context, call permission.ToolCall) (permission.Decision, error) {
	m.calls = append(m.calls, call)
	return m.decision, nil
}

func (m *searchRecordingManager) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

// TestTheLoopGoesOnAfterAPausedTurn checks that a response that paused the
// loop of the provider does not end the turn: the request is sent again
// with the content of the paused one.
func TestTheLoopGoesOnAfterAPausedTurn(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		{
			Content: []provider.Content{
				{Type: provider.BlockText, Text: "Let me look that up."},
				{Type: provider.BlockServerToolUse, ID: "srvtoolu_1", Name: "web_search", Input: map[string]any{"query": "golang"}},
				{Type: provider.BlockServerToolResult, ToolUseID: "srvtoolu_1"},
			},
			StopReason: "pause_turn",
		},
		textResponse("the answer"),
	}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
	})

	resp, err := loop.Run(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "the answer" {
		t.Fatalf("text = %q, want %q", resp.Text(), "the answer")
	}
	if len(prov.requests) != 2 {
		t.Fatalf("the loop made %d requests, want 2", len(prov.requests))
	}

	// The content of the paused turn is in the conversation, so the
	// second request carries it.
	messages := loop.Messages()
	if len(messages) != 3 {
		t.Fatalf("the conversation has %d messages, want 3", len(messages))
	}
	assistant := messages[1]
	if assistant.Role != provider.RoleAssistant {
		t.Fatalf("the second message is a %q, want an assistant message", assistant.Role)
	}

	var sawCall bool
	for _, block := range assistant.Content {
		if block.Type == provider.BlockServerToolUse {
			sawCall = true
		}
	}
	if !sawCall {
		t.Fatal("the call of the provider is not in the conversation")
	}
}

// TestTheSearchOfTheProviderIsAskedAboutOnce checks that the session asks
// the user about the search of the provider once, and that the answer lasts
// for the session.
func TestTheSearchOfTheProviderIsAskedAboutOnce(t *testing.T) {
	prov := &searchingProvider{
		fakeProvider: fakeProvider{responses: []*provider.Response{
			textResponse("one"),
			textResponse("two"),
		}},
		offers: true,
	}
	manager := &searchRecordingManager{decision: permission.Allow}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: manager,
	})

	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "again"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var searches int
	for _, call := range manager.calls {
		if call.Name == "web_search" {
			searches++
		}
	}
	if searches != 1 {
		t.Fatalf("the session asked about the search %d times, want 1", searches)
	}

	for _, req := range prov.requests {
		if !req.WebSearch {
			t.Fatal("a request of the session did not carry the search of the provider")
		}
	}
}

// TestTheSearchOfTheProviderIsOffInPlanMode checks that an approval of
// the server search given in another mode does not carry into plan mode:
// the request built in plan mode forces the search off, and resetting
// the decision on a mode change makes the session ask again afterwards.
func TestTheSearchOfTheProviderIsOffInPlanMode(t *testing.T) {
	prov := &searchingProvider{
		fakeProvider: fakeProvider{responses: []*provider.Response{
			textResponse("one"),
			textResponse("two"),
			textResponse("three"),
		}},
		offers: true,
	}
	manager := &searchRecordingManager{decision: permission.Allow}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: manager,
	})

	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !prov.requests[0].WebSearch {
		t.Fatal("the first request does not carry the approved server search")
	}

	manager.mode = permission.ModePlan
	if _, err := loop.Run(context.Background(), "plan this"); err != nil {
		t.Fatalf("Run in plan mode: %v", err)
	}
	if prov.requests[1].WebSearch {
		t.Fatal("a request in plan mode carries the server search approved in another mode")
	}

	// Leaving plan mode through a mode change invalidates the cached
	// approval: the session is asked again, and asks once.
	loop.ResetServerSearchDecision()
	manager.mode = permission.ModeDefault
	if _, err := loop.Run(context.Background(), "again"); err != nil {
		t.Fatalf("Run after plan mode: %v", err)
	}
	if !prov.requests[2].WebSearch {
		t.Fatal("the request after leaving plan mode does not carry the re-approved server search")
	}
	var searches int
	for _, call := range manager.calls {
		if call.Name == "web_search" {
			searches++
		}
	}
	if searches != 2 {
		t.Fatalf("the session asked about the search %d times, want 2 (once per mode epoch)", searches)
	}
}

// TestTheSearchIsOffWhenTheProviderHasNone checks that a provider that does
// not search on its own servers is never asked about it.
func TestTheSearchIsOffWhenTheProviderHasNone(t *testing.T) {
	prov := &searchingProvider{
		fakeProvider: fakeProvider{responses: []*provider.Response{textResponse("one")}},
		offers:       false,
	}
	manager := &searchRecordingManager{decision: permission.Allow}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: manager,
	})

	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, call := range manager.calls {
		if call.Name == "web_search" {
			t.Fatal("the session asked about a search the provider does not have")
		}
	}
	for _, req := range prov.requests {
		if req.WebSearch {
			t.Fatal("a request of the session carried a search the provider does not have")
		}
	}
}

// TestTheSearchIsOffWhenTheUserRefusesIt checks that a refusal of the user
// keeps the search out of the requests.
func TestTheSearchIsOffWhenTheUserRefusesIt(t *testing.T) {
	prov := &searchingProvider{
		fakeProvider: fakeProvider{responses: []*provider.Response{textResponse("one")}},
		offers:       true,
	}
	manager := &searchRecordingManager{decision: permission.Deny}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: manager,
	})

	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, req := range prov.requests {
		if req.WebSearch {
			t.Fatal("a request of the session carried the search the user refused")
		}
	}
}

// TestTheSearchOfTheProviderNeedsTheToolsOfTheModel checks that the search
// of the provider does not replace the tools of the model: both are in the
// request.
func TestTheSearchOfTheProviderNeedsTheToolsOfTheModel(t *testing.T) {
	prov := &searchingProvider{
		fakeProvider: fakeProvider{responses: []*provider.Response{textResponse("one")}},
		offers:       true,
	}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "fake_tool"}),
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(prov.requests) != 1 {
		t.Fatalf("the loop made %d requests, want 1", len(prov.requests))
	}
	if len(prov.requests[0].Tools) != 1 {
		t.Fatalf("the request holds %d tools, want 1", len(prov.requests[0].Tools))
	}
}

// TestTheLoopEndsWhenTheProviderRunsOutOfTurns checks that a provider that
// pauses for ever does not keep the loop for ever: the final turn of the
// cap is the wrap-up, and its text is the final answer even when the stop
// reason still says pause_turn.
func TestTheLoopEndsWhenTheProviderRunsOutOfTurns(t *testing.T) {
	responses := make([]*provider.Response, 10)
	for i := range responses {
		responses[i] = &provider.Response{
			Content:    []provider.Content{{Type: provider.BlockText, Text: "still looking"}},
			StopReason: "pause_turn",
		}
	}
	prov := &fakeProvider{responses: responses}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		MaxTurns:   3,
	})

	resp, err := loop.Run(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Run: %v, want the final turn to end the run with its report", err)
	}
	if resp.Text() != "still looking" {
		t.Errorf("text = %q, want still looking", resp.Text())
	}
	if len(prov.requests) != 3 {
		t.Errorf("the provider was called %d times, want 3", len(prov.requests))
	}
	if len(prov.requests[2].Tools) != 0 {
		t.Errorf("the final turn offers %d tools, want none", len(prov.requests[2].Tools))
	}
}

// TestTheOrderOfTheProviderWinsForABlockItDoesNotModel checks that the
// blocks of a tool the provider ran keep the order the provider gave them.
//
// The result of a search answers the call of the turn before it, and the
// provider checks that the two follow each other. A text in front of the
// result breaks the pair, and the provider refuses the request: the live
// run of the first of December 2026 failed with "tool call result does
// not follow tool call" until the order was left alone.
func TestTheOrderOfTheProviderWinsForABlockItDoesNotModel(t *testing.T) {
	content := []provider.Content{
		{Type: provider.BlockText, Text: "the answer"},
		{Type: provider.BlockServerToolResult, ToolUseID: "srvtoolu_1"},
		{Type: provider.BlockServerToolUse, ID: "srvtoolu_2", Name: "web_search"},
		{Type: provider.BlockToolUse, ID: "toolu_1", Name: "shell"},
	}

	got := normalizeContent(content)
	if len(got) != len(content) {
		t.Fatalf("the content holds %d blocks, want %d", len(got), len(content))
	}
	for i, block := range got {
		if block.Type != content[i].Type {
			t.Fatalf("block %d is a %q, want a %q: the order of the provider has to win",
				i, block.Type, content[i].Type)
		}
	}
}

// TestTheReasoningOfTheProviderIsNotDropped checks that a block the
// harness does not model stays in the conversation: the provider checks
// the shape of the conversation it gets back.
func TestTheReasoningOfTheProviderIsNotDropped(t *testing.T) {
	content := []provider.Content{
		{Type: provider.BlockOpaque},
		{Type: provider.BlockText, Text: "the answer"},
	}

	got := normalizeContent(content)
	if len(got) != 2 {
		t.Fatalf("the content holds %d blocks, want 2", len(got))
	}
	if got[0].Type != provider.BlockOpaque {
		t.Fatalf("the first block is a %q, want the block of the provider", got[0].Type)
	}
}

// TestTheTextComesFirstInAPlainTurn checks that the order of a turn
// without a block the provider ran is the one of the transcript: the text
// first, then the calls.
func TestTheTextComesFirstInAPlainTurn(t *testing.T) {
	content := []provider.Content{
		{Type: provider.BlockToolUse, ID: "toolu_1", Name: "shell"},
		{Type: provider.BlockText, Text: "the answer"},
	}

	got := normalizeContent(content)
	if len(got) != 2 {
		t.Fatalf("the content holds %d blocks, want 2", len(got))
	}
	if got[0].Type != provider.BlockText {
		t.Fatalf("the first block is a %q, want the text", got[0].Type)
	}
}

package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

type loopAsker struct{ answer string }

func (a loopAsker) AskUser(_ context.Context, _ tools.Question) (string, error) {
	return a.answer, nil
}

func askLoop(prov provider.Provider, asker tools.Asker) *Loop {
	registry := tools.NewRegistry(tools.NewAskUser(asker))
	return New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})
}

func TestAskUserRoundTripInTheLoop(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "ask_user", map[string]any{
			"question": "Which theme?", "options": []any{"dark", "light"},
		}),
		textResponse("done"),
	}}
	loop := askLoop(prov, loopAsker{answer: "light"})

	if _, err := loop.Run(context.Background(), "ask me"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("the model was called %d times, want 2", len(prov.requests))
	}
	if !strings.Contains(requestText(prov.requests[1]), "The user answered: light") {
		t.Errorf("the second request did not carry the answer:\n%s", requestText(prov.requests[1]))
	}
}

func TestAskUserUnattendedRefusesInTheLoop(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "ask_user", map[string]any{
			"question": "Which theme?", "options": []any{"dark", "light"},
		}),
		textResponse("done"),
	}}
	loop := askLoop(prov, nil)

	if _, err := loop.Run(context.Background(), "ask me"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("the model was called %d times, want 2", len(prov.requests))
	}
	// The refusal reaches the model as the tool error; no answer is
	// fabricated into the result.
	text := requestText(prov.requests[1])
	if !strings.Contains(text, "nobody can answer questions") {
		t.Errorf("the second request did not carry the refusal:\n%s", text)
	}
	if strings.Contains(text, "The user answered:") {
		t.Errorf("an unattended run fabricated an answer:\n%s", text)
	}
}

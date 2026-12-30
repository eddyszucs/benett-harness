package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type stubAsker struct {
	answer string
	err    error
	got    Question
	calls  int
}

func (s *stubAsker) AskUser(_ context.Context, q Question) (string, error) {
	s.calls++
	s.got = q
	return s.answer, s.err
}

func TestAskUserRoundTrip(t *testing.T) {
	asker := &stubAsker{answer: "blue"}
	tool := NewAskUser(asker)

	out, err := tool.Run(context.Background(), map[string]any{
		"question": "Which color?",
		"options":  []any{"red", "blue"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "The user answered: blue" {
		t.Errorf("out = %q, want the answer of the user", out)
	}
	if asker.got.AllowText != true {
		t.Errorf("allow_text default = %v, want true", asker.got.AllowText)
	}
}

func TestAskUserRefusals(t *testing.T) {
	valid := map[string]any{
		"question": "Pick one?",
		"options":  []any{"a", "b"},
	}
	tests := []struct {
		name   string
		tool   *AskUser
		args   map[string]any
		substr string
	}{
		{
			name:   "unattended session has nobody to answer",
			tool:   NewAskUser(nil),
			args:   valid,
			substr: "nobody can answer",
		},
		{
			name:   "the asker refusal is an error, never an answer",
			tool:   NewAskUser(&stubAsker{err: errors.New("the user did not answer the question")}),
			args:   valid,
			substr: "did not answer",
		},
		{
			name:   "an empty answer is not fabricated into a choice",
			tool:   NewAskUser(&stubAsker{answer: "  "}),
			args:   valid,
			substr: "was not answered",
		},
		{
			name:   "one option is not a choice",
			tool:   NewAskUser(&stubAsker{answer: "a"}),
			args:   map[string]any{"question": "Pick?", "options": []any{"a"}},
			substr: "at least two",
		},
		{
			name:   "empty question",
			tool:   NewAskUser(&stubAsker{answer: "a"}),
			args:   map[string]any{"question": " ", "options": []any{"a", "b"}},
			substr: "question is empty",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.tool.Run(context.Background(), tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.substr) {
				t.Fatalf("Run error = %v (out %q), want substring %q", err, out, tc.substr)
			}
			if out != "" {
				t.Errorf("a refused question returned %q, want no answer text", out)
			}
		})
	}
}

func TestAskUserPolicy(t *testing.T) {
	policy, declared := PolicyOf(NewAskUser(nil))
	if !declared {
		t.Fatal("ask_user declares no policy")
	}
	if !policy.SelfApproved || !policy.PlanAllowed {
		t.Errorf("ask_user policy = %+v, want self-approved and plan-allowed", policy)
	}
}

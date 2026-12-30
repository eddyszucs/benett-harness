package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type stubActivator struct {
	note string
	err  error
	name string
	args string
}

func (s *stubActivator) ActivateSkill(name, arguments string) (string, error) {
	s.name, s.args = name, arguments
	return s.note, s.err
}

func TestSkillToolActivatesByNameOnly(t *testing.T) {
	act := &stubActivator{note: "Skill \"review\" activated"}
	tool := NewSkill(act)

	out, err := tool.Run(context.Background(), map[string]any{"name": "review", "arguments": "the diff"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != act.note {
		t.Errorf("out = %q, want the activator note %q", out, act.note)
	}
	if act.name != "review" || act.args != "the diff" {
		t.Errorf("activator got (%q, %q), want (review, the diff)", act.name, act.args)
	}
}

func TestSkillToolRefusals(t *testing.T) {
	tests := []struct {
		name   string
		tool   *Skill
		args   map[string]any
		substr string
	}{
		{"no registry in the session", NewSkill(nil), map[string]any{"name": "review"}, "no skill registry"},
		{"empty name", NewSkill(&stubActivator{note: "x"}), map[string]any{"name": "  "}, "the name is empty"},
		{"activator refuses", NewSkill(&stubActivator{err: errors.New("no skill named \"x\"")}), map[string]any{"name": "x"}, "no skill named"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.tool.Run(context.Background(), tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.substr) {
				t.Fatalf("Run error = %v (out %q), want substring %q", err, out, tc.substr)
			}
		})
	}
}

func TestSkillToolPolicy(t *testing.T) {
	policy, declared := PolicyOf(NewSkill(nil))
	if !declared {
		t.Fatal("skill declares no policy")
	}
	if !policy.SelfApproved || !policy.PlanAllowed {
		t.Errorf("skill policy = %+v, want self-approved and plan-allowed", policy)
	}
	if policy.Subagent != SubagentExcluded {
		t.Errorf("skill subagent access = %v, want SubagentExcluded (hidden in subagents)", policy.Subagent)
	}
}

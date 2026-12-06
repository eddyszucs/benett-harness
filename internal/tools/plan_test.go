package tools

import (
	"context"
	"strings"
	"testing"
)

func TestPlanAsksTheUserAndReportsTheApproval(t *testing.T) {
	approver := &fakeApprover{approved: true}
	decider := &fakeDecider{}
	tool := NewPlan(approver, decider)

	out, err := tool.Run(context.Background(), map[string]any{"plan": "1. read the config"})
	if err != nil {
		t.Fatalf("the tool failed: %v", err)
	}

	if approver.plan != "1. read the config" {
		t.Fatalf("the user was asked about %q, want the plan of the call", approver.plan)
	}
	if !strings.Contains(out, "approved") {
		t.Fatalf("the result does not report the approval:\n%s", out)
	}
	if len(decider.decided) != 1 || !decider.decided[0] {
		t.Fatalf("the decision was recorded as %v, want one approval", decider.decided)
	}
}

func TestPlanReportsTheRefusal(t *testing.T) {
	approver := &fakeApprover{approved: false}
	decider := &fakeDecider{}
	tool := NewPlan(approver, decider)

	out, err := tool.Run(context.Background(), map[string]any{"plan": "1. read the config"})
	if err != nil {
		t.Fatalf("the tool failed: %v", err)
	}

	if !strings.Contains(out, "refused") {
		t.Fatalf("the result does not report the refusal:\n%s", out)
	}
	if len(decider.decided) != 1 || decider.decided[0] {
		t.Fatalf("the decision was recorded as %v, want one refusal", decider.decided)
	}
}

func TestPlanWithoutAnApprover(t *testing.T) {
	tool := NewPlan(nil, &fakeDecider{})

	_, err := tool.Run(context.Background(), map[string]any{"plan": "1. read the config"})
	if err == nil {
		t.Fatal("the plan was accepted without anybody to approve it")
	}
	if !strings.Contains(err.Error(), "nobody can approve") {
		t.Fatalf("the error %q does not say that nobody can approve", err)
	}
}

func TestPlanNeedsAPlan(t *testing.T) {
	tool := NewPlan(&fakeApprover{}, &fakeDecider{})

	if _, err := tool.Run(context.Background(), map[string]any{}); err == nil {
		t.Fatal("the plan without a text was accepted")
	}
	if _, err := tool.Run(context.Background(), map[string]any{"plan": "  "}); err == nil {
		t.Fatal("the empty plan was accepted")
	}
}

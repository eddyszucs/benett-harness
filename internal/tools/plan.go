// The plan tool: the way out of the plan mode.
//
// The plan mode exists: the permission layer denies the writes and the
// shell, and the reads are allowed. What was missing is the way out — the
// model presents a plan, the user reads it and decides, and the session
// continues with the writes.
//
// Where the plan is presented: in a modal of its own, the way the approval
// modal is. The plan is shown as it is, not as a summary of it: the user
// decides about the plan they read, and a summary is not the plan.
//
// How the approval is recorded: the decision is the user's, taken in that
// modal, and it is recorded in two places. The mode of the policy changes
// from plan to acceptEdits, and that is what lets the writes that follow
// the plan run. The plan itself is in the transcript, because the call of
// the tool carries it and the transcript records the calls.
//
// Whether the change survives: it survives the session. The mode stays
// acceptEdits until something changes it, because the harness cannot know
// when the plan is done. The approval of one plan is not the approval of
// the next one: the tool asks every time, whatever the mode is. The mode
// change relaxes the writes; it never pre-approves a plan.

package tools

import (
	"context"
	"fmt"
	"strings"
)

// PlanApprover shows a plan to the user and returns the decision.
//
// The interface lives here, in the package that consumes it: the plan tool
// does not know how the user is asked.
type PlanApprover interface {
	// ApprovePlan shows the plan and waits for the answer of the user.
	// It returns true when the user approved the plan.
	ApprovePlan(ctx context.Context, plan string) (bool, error)
}

// PlanDecider records what the user decided about a plan.
//
// The interface lives here, in the package that consumes it: the plan tool
// does not know how a mode is stored, and the permission package must not
// depend on the tools.
type PlanDecider interface {
	// PlanDecided records the decision of the user about a plan.
	//
	// An approved plan lets the session out of the plan mode: the writes
	// that follow it are allowed. A refused plan changes nothing.
	PlanDecided(approved bool)
}

// Plan presents a plan to the user.
type Plan struct {
	approver PlanApprover
	decider  PlanDecider
}

var _ Tool = (*Plan)(nil)

// NewPlan returns the plan tool.
func NewPlan(approver PlanApprover, decider PlanDecider) *Plan {
	return &Plan{approver: approver, decider: decider}
}

// Name returns the tool name the model calls.
func (p *Plan) Name() string { return "plan" }

// Policy implements PolicyProvider.
func (p *Plan) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		PlanAllowed:  true,
		Category:     "other",
		Subagent:     SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (p *Plan) Description() string {
	return "Present a plan to the user and wait for the decision. " +
		"Use it when the session is in the plan mode and the plan is ready: write the plan in markdown, " +
		"with the steps and the files they touch, and the user either approves it or sends it back. " +
		"An approved plan lets the session out of the plan mode, so the edits of the plan can run. " +
		"One plan is one decision: present the plan again after a change, the approval of the last one does " +
		"not cover the next."
}

// Schema returns the JSON Schema of the arguments.
func (p *Plan) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"plan": map[string]any{
				"type":        "string",
				"description": "The plan, in markdown: the steps and the files they touch.",
			},
		},
		"required": []string{"plan"},
	}
}

// Run presents the plan and returns the decision of the user.
//
// A plan that nobody can approve is an error the model can read: the run
// has no way to leave the plan mode, and the model has to say so instead of
// pretending that a plan was approved.
func (p *Plan) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "plan"); err != nil {
		return "", err
	}

	text, err := requireString("plan", args, "plan")
	if err != nil {
		return "", err
	}

	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("plan: the plan is empty")
	}

	if p.approver == nil {
		return "", fmt.Errorf("plan: nobody can approve a plan in this session")
	}

	approved, err := p.approver.ApprovePlan(ctx, text)
	if err != nil {
		return "", fmt.Errorf("plan: %w", err)
	}

	if p.decider != nil {
		p.decider.PlanDecided(approved)
	}

	if !approved {
		return "The user refused the plan. The session stays in the plan mode: " +
			"revise the plan and present it again.", nil
	}

	return "The user approved the plan. The session is out of the plan mode and the edits of the plan are " +
		"allowed now: carry the plan out.", nil
}

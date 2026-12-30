// The factory tools: what the model does with an active playbook.
//
// Three tools, and they are offered only while a factory is live. The
// playbook itself is not a tool result: it reaches the model as the last
// system block of every request, and the tools only record, re-read and
// hand over the steps.
//
// The tools change the state of the session and nothing else, so they are
// self-approved: asking the user to approve a note in the ledger would be
// noise, and the closing check is what actually proves the work.

package tools

import (
	"context"
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/factories"
)

// FactoryEngine is what the factory tools need from the session.
type FactoryEngine interface {
	// HasActive reports whether a factory is live.
	HasActive() bool

	// Step records the progress of the model on a step.
	Step(factoryID string, step int, status factories.StepStatus, note string) (string, error)

	// Show returns the whole playbook of a run.
	Show(factoryID string) (string, error)

	// Brief returns what a delegation brief must carry.
	Brief(factoryID string) (string, error)
}

// FactoryStep records progress on a step of an active factory.
type FactoryStep struct {
	engine FactoryEngine
}

var _ Tool = (*FactoryStep)(nil)
var _ Gated = (*FactoryStep)(nil)

// NewFactoryStep returns the factory_step tool.
func NewFactoryStep(engine FactoryEngine) *FactoryStep {
	return &FactoryStep{engine: engine}
}

// Name returns the tool name the model calls.
func (t *FactoryStep) Name() string { return "factory_step" }

// Policy implements PolicyProvider.
//
// No PlanAllowed: recording a step attests state of the playbook, a
// mutation plan mode must not make. factory_show and factory_brief
// stay plan-safe because they only read.
func (t *FactoryStep) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Enabled implements Gated.
func (t *FactoryStep) Enabled() bool { return t.engine != nil && t.engine.HasActive() }

// Description tells the model what the tool does.
func (t *FactoryStep) Description() string {
	return "Record progress on a step of the active factory playbook. " +
		"Use done when you did the work, attested when a closing step has no machine check and you are claiming it, " +
		"and blocked when two active factories give conflicting instructions for the same action. " +
		"A closing step with a verify predicate does not close on this call: it closes when the session observes the " +
		"evidence itself. The call records the step; it does not perform it."
}

// Schema returns the JSON Schema of the arguments.
func (t *FactoryStep) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"factory": map[string]any{
				"type":        "string",
				"description": "The factory id. Required when more than one factory is active.",
			},
			"step": map[string]any{
				"type":        "integer",
				"description": "The number of the step in the playbook.",
			},
			"status": map[string]any{
				"type":        "string",
				"description": "done, attested or blocked.",
				"enum":        []string{"done", "attested", "blocked"},
			},
			"note": map[string]any{
				"type":        "string",
				"description": "What was done, or what the conflict is.",
			},
		},
		"required": []string{"step", "status"},
	}
}

// Run records the step.
func (t *FactoryStep) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "factory_step"); err != nil {
		return "", err
	}
	if t.engine == nil {
		return "", fmt.Errorf("factory_step: the session has no factories")
	}

	factoryID, err := optionalString("factory_step", args, "factory", "")
	if err != nil {
		return "", err
	}
	step, ok, err := optionalInt("factory_step", args, "step")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("factory_step: missing required argument \"step\"")
	}
	status, err := requireString("factory_step", args, "status")
	if err != nil {
		return "", err
	}
	note, err := optionalString("factory_step", args, "note", "")
	if err != nil {
		return "", err
	}

	return t.engine.Step(factoryID, step, factories.StepStatus(status), note)
}

// FactoryShow returns a whole playbook and forces a full injection.
type FactoryShow struct {
	engine FactoryEngine
}

var _ Tool = (*FactoryShow)(nil)
var _ Gated = (*FactoryShow)(nil)

// NewFactoryShow returns the factory_show tool.
func NewFactoryShow(engine FactoryEngine) *FactoryShow {
	return &FactoryShow{engine: engine}
}

// Name returns the tool name the model calls.
func (t *FactoryShow) Name() string { return "factory_show" }

// Policy implements PolicyProvider.
func (t *FactoryShow) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		PlanAllowed:  true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Enabled implements Gated.
func (t *FactoryShow) Enabled() bool { return t.engine != nil && t.engine.HasActive() }

// Description tells the model what the tool does.
func (t *FactoryShow) Description() string {
	return "Return the whole playbook of an active factory and make the next model call carry it again. " +
		"Use it when the injected block has been shortened to a digest and you need the steps verbatim."
}

// Schema returns the JSON Schema of the arguments.
func (t *FactoryShow) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"factory": map[string]any{
				"type":        "string",
				"description": "The factory id. Required when more than one factory is active.",
			},
		},
	}
}

// Run returns the playbook.
func (t *FactoryShow) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "factory_show"); err != nil {
		return "", err
	}
	if t.engine == nil {
		return "", fmt.Errorf("factory_show: the session has no factories")
	}
	factoryID, err := optionalString("factory_show", args, "factory", "")
	if err != nil {
		return "", err
	}
	return t.engine.Show(factoryID)
}

// FactoryBrief lists what a delegation brief must carry.
type FactoryBrief struct {
	engine FactoryEngine
}

var _ Tool = (*FactoryBrief)(nil)
var _ Gated = (*FactoryBrief)(nil)

// NewFactoryBrief returns the factory_brief tool.
func NewFactoryBrief(engine FactoryEngine) *FactoryBrief {
	return &FactoryBrief{engine: engine}
}

// Name returns the tool name the model calls.
func (t *FactoryBrief) Name() string { return "factory_brief" }

// Policy implements PolicyProvider.
func (t *FactoryBrief) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		PlanAllowed:  true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Enabled implements Gated.
func (t *FactoryBrief) Enabled() bool { return t.engine != nil && t.engine.HasActive() }

// Description tells the model what the tool does.
func (t *FactoryBrief) Description() string {
	return "Return the steps and closing checks an active factory requires, in the form a delegation brief must carry. " +
		"Use it before calling task: a subagent does not receive the playbook, so the brief is the only place its steps can be. " +
		"The work a subagent does still counts as evidence for the parent's closing checks."
}

// Schema returns the JSON Schema of the arguments.
func (t *FactoryBrief) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"factory": map[string]any{
				"type":        "string",
				"description": "The factory id. Required when more than one factory is active.",
			},
		},
	}
}

// Run returns the brief.
func (t *FactoryBrief) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "factory_brief"); err != nil {
		return "", err
	}
	if t.engine == nil {
		return "", fmt.Errorf("factory_brief: the session has no factories")
	}
	factoryID, err := optionalString("factory_brief", args, "factory", "")
	if err != nil {
		return "", err
	}
	return t.engine.Brief(factoryID)
}

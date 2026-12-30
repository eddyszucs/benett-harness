// The skill tool: the model-side way to invoke a skill.
//
// A skill body is a procedure, not a tool result. Returning the body as the
// result of a tool call would put it in the conversation, where a measured
// live run showed it losing against a rule of the project instructions that
// is already in the system prompt. So this tool does not return the body: it
// hands the name to the loop, the loop resolves it against the registry of
// the session and appends the rendered block to the trailing per-call texts
// of the next request, after the static system blocks (which stay
// byte-identical). The result the model reads is a one-line confirmation.
//
// Who may invoke: the model, for every skill of the session, including a
// skill the user marked user-invocable: false — that field gates the /name
// path only. A skill of a plugin keeps its provenance in the rendered block:
// the block states that it does not override the rules of the session or the
// instructions of the project files (invariant of skills.Invocation).
//
// A subagent never receives this tool: the policy declares
// SubagentExcluded, so the child registry is built without it, the same
// structural hiding the task tool gets.

package tools

import (
	"context"
	"fmt"
	"strings"
)

// SkillToolName is the name of the skill tool.
const SkillToolName = "skill"

// SkillActivator loads a skill into the next request of the loop.
//
// The interface lives here, in the package that consumes it: the tool does
// not know how a skill is resolved or where its body lands. The return value
// is a short note for the model (what was activated, and any tool
// restriction the skill declared); the body itself never travels back
// through the tool result.
type SkillActivator interface {
	// ActivateSkill resolves name and returns the note for the result.
	ActivateSkill(name, arguments string) (string, error)
}

// Skill is the model-callable skill tool.
type Skill struct {
	activator SkillActivator
}

var _ Tool = (*Skill)(nil)

// NewSkill returns the skill tool bound to activator. A nil activator makes
// every call fail loudly: a session without a skill registry has nothing to
// activate, and the model must read that instead of a fabricated success.
func NewSkill(activator SkillActivator) *Skill {
	return &Skill{activator: activator}
}

// Name returns the tool name the model calls.
func (s *Skill) Name() string { return SkillToolName }

// Policy implements PolicyProvider.
func (s *Skill) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		PlanAllowed:  true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (s *Skill) Description() string {
	return "Load the body of a skill of this session when the task matches its description. " +
		"The body is not returned here: it is added to the instructions of the next request and " +
		"applies from then on, within the rules of the session and the instructions of the project. " +
		"Call it once per skill; calling it again with the same name changes nothing."
}

// Schema returns the JSON Schema of the arguments.
func (s *Skill) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name": map[string]any{
				"type":        "string",
				"description": "The name of the skill, exactly as listed in the skills of the system prompt.",
			},
			"arguments": map[string]any{
				"type":        "string",
				"description": "Optional arguments for the skill, carried into its block like the arguments of /name.",
			},
		},
		"required":             []string{"name"},
		"additionalProperties": false,
	}
}

// Run activates the named skill through the loop and returns its note.
func (s *Skill) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, SkillToolName); err != nil {
		return "", err
	}

	name, err := requireString(SkillToolName, args, "name")
	if err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("skill: the name is empty")
	}
	arguments, err := optionalString(SkillToolName, args, "arguments", "")
	if err != nil {
		return "", err
	}

	if s.activator == nil {
		return "", fmt.Errorf("skill: this session has no skill registry to activate %q from", name)
	}

	note, err := s.activator.ActivateSkill(name, arguments)
	if err != nil {
		return "", fmt.Errorf("skill: %w", err)
	}
	return note, nil
}

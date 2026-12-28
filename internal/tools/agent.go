// The background agent tools: the tools that let the model spawn several
// subagents at once and steer, wait on or close them.
//
// The task tool runs one subagent and waits for its result. These tools run
// a subagent in the background and return a handle at once, so several can
// work in parallel while the model keeps going: agent_spawn starts one,
// agent_list shows them, agent_steer sends one an instruction, agent_wait
// collects its result and agent_close stops or discards it.
//
// The depth limit is one: a subagent never receives these tools.

package tools

import (
	"context"
	"fmt"
	"strings"
)

// AgentInfo is one background agent as the agent_list tool reads it.
type AgentInfo struct {
	// ID is the handle of the agent.
	ID string

	// Agent is the name of the subagent definition.
	Agent string

	// Brief is the first line of the brief.
	Brief string

	// State is one of working, needs-input, done or failed.
	State string

	// Activities are the last tool calls of the child, oldest first.
	Activities []string

	// Result is the final result of the child, when it finished.
	Result string

	// Err is the failure of the child, when it failed.
	Err string
}

// AgentController runs the background agents of a session.
//
// The interface lives here, in the package that consumes it: the tools
// package asks about the agents and does not know how one is run.
type AgentController interface {
	// SpawnAgent starts a subagent in the background and returns its
	// handle.
	SpawnAgent(ctx context.Context, agent, brief string) (string, error)

	// SteerAgent queues an instruction for a running background agent.
	SteerAgent(handle, message string) error

	// WaitAgent waits for a background agent and returns its result.
	WaitAgent(ctx context.Context, handle string) (string, error)

	// CloseAgent cancels a running background agent or discards a
	// finished one.
	CloseAgent(handle string) error

	// AgentInfos returns the background agents of the session.
	AgentInfos() []AgentInfo
}

// AgentSpawn starts a subagent in the background.
type AgentSpawn struct {
	agents AgentController
}

var _ Tool = (*AgentSpawn)(nil)

// NewAgentSpawn returns an agent_spawn tool.
func NewAgentSpawn(agents AgentController) *AgentSpawn {
	return &AgentSpawn{agents: agents}
}

// Name returns the tool name the model calls.
func (t *AgentSpawn) Name() string { return "agent_spawn" }

// Policy implements PolicyProvider.
func (t *AgentSpawn) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *AgentSpawn) Description() string {
	return "Start a subagent in the background and return its handle immediately. " +
		"Several agents can run at once: spawn as many as the work needs, keep working, and collect " +
		"their results with agent_wait (which blocks until one is done). " +
		"Use agent_steer to add an instruction to a running agent, agent_list to see their states, " +
		"and agent_close to cancel or discard one. The available agents are listed in the system prompt; " +
		"an agent that is not listed there does not exist. A subagent cannot run another subagent."
}

// Schema returns the JSON Schema of the arguments.
func (t *AgentSpawn) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"agent": map[string]any{
				"type":        "string",
				"description": "Name of the agent to run, exactly as it is listed in the system prompt.",
			},
			"brief": map[string]any{
				"type":        "string",
				"description": "The brief: what the subagent has to do, and what it has to return.",
			},
		},
		"required": []string{"agent", "brief"},
	}
}

// Run starts the subagent and returns its handle.
func (t *AgentSpawn) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "agent_spawn"); err != nil {
		return "", err
	}
	if t.agents == nil {
		return "", fmt.Errorf("agent_spawn: no subagents are configured")
	}
	agent, err := requireString("agent_spawn", args, "agent")
	if err != nil {
		return "", err
	}
	brief, err := requireString("agent_spawn", args, "brief")
	if err != nil {
		return "", err
	}

	handle, err := t.agents.SpawnAgent(ctx, agent, brief)
	if err != nil {
		return "", fmt.Errorf("agent_spawn: %w", err)
	}
	return fmt.Sprintf("spawned %s (%s)", handle, agent), nil
}

// AgentSteer sends an instruction to a running background agent.
type AgentSteer struct {
	agents AgentController
}

var _ Tool = (*AgentSteer)(nil)

// NewAgentSteer returns an agent_steer tool.
func NewAgentSteer(agents AgentController) *AgentSteer {
	return &AgentSteer{agents: agents}
}

// Name returns the tool name the model calls.
func (t *AgentSteer) Name() string { return "agent_steer" }

// Policy implements PolicyProvider.
func (t *AgentSteer) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *AgentSteer) Description() string {
	return "Send an instruction to a running background agent. The message is delivered at its next turn. " +
		"The handle comes from agent_spawn or agent_list; an unknown or finished handle is an error."
}

// Schema returns the JSON Schema of the arguments.
func (t *AgentSteer) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"handle": map[string]any{
				"type":        "string",
				"description": "The handle of the background agent, as agent_spawn returned it.",
			},
			"message": map[string]any{
				"type":        "string",
				"description": "The instruction to deliver to the agent.",
			},
		},
		"required": []string{"handle", "message"},
	}
}

// Run sends the steer.
func (t *AgentSteer) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "agent_steer"); err != nil {
		return "", err
	}
	if t.agents == nil {
		return "", fmt.Errorf("agent_steer: no subagents are configured")
	}
	handle, err := requireString("agent_steer", args, "handle")
	if err != nil {
		return "", err
	}
	message, err := requireString("agent_steer", args, "message")
	if err != nil {
		return "", err
	}

	if err := t.agents.SteerAgent(handle, message); err != nil {
		return "", fmt.Errorf("agent_steer: %w", err)
	}
	return fmt.Sprintf("steered %s", handle), nil
}

// AgentWait waits for a background agent and returns its result.
type AgentWait struct {
	agents AgentController
}

var _ Tool = (*AgentWait)(nil)

// NewAgentWait returns an agent_wait tool.
func NewAgentWait(agents AgentController) *AgentWait {
	return &AgentWait{agents: agents}
}

// Name returns the tool name the model calls.
func (t *AgentWait) Name() string { return "agent_wait" }

// Policy implements PolicyProvider.
func (t *AgentWait) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Polling:      true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *AgentWait) Description() string {
	return "Wait for a background agent to finish and return its final result. " +
		"Blocks until the agent is done or the call is canceled; the result is the text the agent returned. " +
		"A failed or canceled agent is an error, never a fabricated result."
}

// Schema returns the JSON Schema of the arguments.
func (t *AgentWait) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"handle": map[string]any{
				"type":        "string",
				"description": "The handle of the background agent, as agent_spawn returned it.",
			},
		},
		"required": []string{"handle"},
	}
}

// Run waits for the agent and returns its result.
func (t *AgentWait) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "agent_wait"); err != nil {
		return "", err
	}
	if t.agents == nil {
		return "", fmt.Errorf("agent_wait: no subagents are configured")
	}
	handle, err := requireString("agent_wait", args, "handle")
	if err != nil {
		return "", err
	}

	result, err := t.agents.WaitAgent(ctx, handle)
	if err != nil {
		return "", fmt.Errorf("agent_wait: %w", err)
	}
	return result, nil
}

// AgentClose cancels or discards a background agent.
type AgentClose struct {
	agents AgentController
}

var _ Tool = (*AgentClose)(nil)

// NewAgentClose returns an agent_close tool.
func NewAgentClose(agents AgentController) *AgentClose {
	return &AgentClose{agents: agents}
}

// Name returns the tool name the model calls.
func (t *AgentClose) Name() string { return "agent_close" }

// Policy implements PolicyProvider.
func (t *AgentClose) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *AgentClose) Description() string {
	return "Close a background agent: cancel it while it is still running, or discard its finished handle " +
		"and result. The handle comes from agent_spawn or agent_list."
}

// Schema returns the JSON Schema of the arguments.
func (t *AgentClose) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"handle": map[string]any{
				"type":        "string",
				"description": "The handle of the background agent, as agent_spawn returned it.",
			},
		},
		"required": []string{"handle"},
	}
}

// Run closes the agent.
func (t *AgentClose) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "agent_close"); err != nil {
		return "", err
	}
	if t.agents == nil {
		return "", fmt.Errorf("agent_close: no subagents are configured")
	}
	handle, err := requireString("agent_close", args, "handle")
	if err != nil {
		return "", err
	}

	if err := t.agents.CloseAgent(handle); err != nil {
		return "", fmt.Errorf("agent_close: %w", err)
	}
	return fmt.Sprintf("closed %s", handle), nil
}

// AgentList lists the background agents of the session.
type AgentList struct {
	agents AgentController
}

var _ Tool = (*AgentList)(nil)

// NewAgentList returns an agent_list tool.
func NewAgentList(agents AgentController) *AgentList {
	return &AgentList{agents: agents}
}

// Name returns the tool name the model calls.
func (t *AgentList) Name() string { return "agent_list" }

// Policy implements PolicyProvider.
func (t *AgentList) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentExcluded,
	}
}

// Description tells the model what the tool does.
func (t *AgentList) Description() string {
	return "List the background agents of this session: one line per agent with its handle, agent name, " +
		"state (working, needs-input, done or failed) and the first line of its brief."
}

// Schema returns the JSON Schema of the arguments.
func (t *AgentList) Schema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}

// Run lists the agents.
func (t *AgentList) Run(ctx context.Context, _ map[string]any) (string, error) {
	if err := checkContext(ctx, "agent_list"); err != nil {
		return "", err
	}
	if t.agents == nil {
		return "", fmt.Errorf("agent_list: no subagents are configured")
	}

	infos := t.agents.AgentInfos()
	if len(infos) == 0 {
		return "no background agents", nil
	}
	lines := make([]string, 0, len(infos))
	for _, info := range infos {
		lines = append(lines, strings.Join([]string{info.ID, info.Agent, info.State, info.Brief}, " "))
	}
	return strings.Join(lines, "\n"), nil
}

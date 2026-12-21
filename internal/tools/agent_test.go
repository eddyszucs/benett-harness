package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeAgentController records the background agent calls it received.
type fakeAgentController struct {
	handle   string
	spawn    []struct{ agent, brief string }
	spawnErr error

	steerHandle  string
	steerMessage string
	steerErr     error

	waitHandle string
	waitResult string
	waitErr    error

	closeHandle string
	closeErr    error

	infos []AgentInfo
}

func (c *fakeAgentController) SpawnAgent(_ context.Context, agent, brief string) (string, error) {
	c.spawn = append(c.spawn, struct{ agent, brief string }{agent: agent, brief: brief})
	return c.handle, c.spawnErr
}

func (c *fakeAgentController) SteerAgent(handle, message string) error {
	c.steerHandle = handle
	c.steerMessage = message
	return c.steerErr
}

func (c *fakeAgentController) WaitAgent(_ context.Context, handle string) (string, error) {
	c.waitHandle = handle
	return c.waitResult, c.waitErr
}

func (c *fakeAgentController) CloseAgent(handle string) error {
	c.closeHandle = handle
	return c.closeErr
}

func (c *fakeAgentController) AgentInfos() []AgentInfo {
	return c.infos
}

func TestAgentToolsDeclareTheirContract(t *testing.T) {
	controller := &fakeAgentController{}
	cases := []struct {
		name     string
		tool     Tool
		required []string
		contains string
	}{
		{
			name:     "agent_spawn",
			tool:     NewAgentSpawn(controller),
			required: []string{"agent", "brief"},
			contains: "agent_wait",
		},
		{
			name:     "agent_steer",
			tool:     NewAgentSteer(controller),
			required: []string{"handle", "message"},
			contains: "agent",
		},
		{
			name:     "agent_wait",
			tool:     NewAgentWait(controller),
			required: []string{"handle"},
			contains: "result",
		},
		{
			name:     "agent_close",
			tool:     NewAgentClose(controller),
			required: []string{"handle"},
			contains: "Close",
		},
		{
			name:     "agent_list",
			tool:     NewAgentList(controller),
			contains: "List",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.tool.Name(); got != tc.name {
				t.Errorf("the name is %q, want %q", got, tc.name)
			}
			if tc.tool.Description() == "" {
				t.Error("the tool has no description")
			}
			if !strings.Contains(tc.tool.Description(), tc.contains) {
				t.Errorf("the description = %q, want it to mention %q", tc.tool.Description(), tc.contains)
			}
			schema := tc.tool.Schema()
			if got, _ := schema["type"].(string); got != "object" {
				t.Errorf("the schema is of the type %q, want object", got)
			}
			properties, _ := schema["properties"].(map[string]any)
			required, _ := schema["required"].([]string)
			for _, name := range tc.required {
				field, ok := properties[name].(map[string]any)
				if !ok {
					t.Errorf("the schema does not declare %q", name)
					continue
				}
				if kind, _ := field["type"].(string); kind != "string" {
					t.Errorf("the property %q has type %q, want string", name, kind)
				}
				if desc, _ := field["description"].(string); strings.TrimSpace(desc) == "" {
					t.Errorf("the property %q has no description", name)
				}
				found := false
				for _, want := range required {
					if want == name {
						found = true
					}
				}
				if !found {
					t.Errorf("the schema does not require %q", name)
				}
			}
		})
	}
}

func TestAgentSpawnStartsTheAgent(t *testing.T) {
	controller := &fakeAgentController{handle: "agent-1"}
	tool := NewAgentSpawn(controller)

	out, err := tool.Run(context.Background(), map[string]any{
		"agent": "reviewer",
		"brief": "review the diff",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "spawned agent-1 (reviewer)" {
		t.Errorf("the output = %q, want spawned agent-1 (reviewer)", out)
	}
	if len(controller.spawn) != 1 {
		t.Fatalf("the spawns = %v, want one", controller.spawn)
	}
	if controller.spawn[0].agent != "reviewer" || controller.spawn[0].brief != "review the diff" {
		t.Errorf("the spawn = %+v, want reviewer with the brief", controller.spawn[0])
	}
}

func TestAgentSpawnReportsAFailure(t *testing.T) {
	controller := &fakeAgentController{spawnErr: errors.New("unknown agent")}
	tool := NewAgentSpawn(controller)

	out, err := tool.Run(context.Background(), map[string]any{"agent": "ghost", "brief": "go"})
	if err == nil {
		t.Fatal("Run returned no error")
	}
	if out != "" {
		t.Errorf("the output = %q, want it empty", out)
	}
	if !strings.Contains(err.Error(), "unknown agent") {
		t.Errorf("the error = %q, want it to carry the failure", err)
	}
}

func TestAgentSteerSendsTheMessage(t *testing.T) {
	controller := &fakeAgentController{}
	tool := NewAgentSteer(controller)

	out, err := tool.Run(context.Background(), map[string]any{
		"handle":  "agent-1",
		"message": "also check the migration",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "steered agent-1" {
		t.Errorf("the output = %q, want steered agent-1", out)
	}
	if controller.steerHandle != "agent-1" || controller.steerMessage != "also check the migration" {
		t.Errorf("the steer = %q / %q, want agent-1 / the message",
			controller.steerHandle, controller.steerMessage)
	}
}

func TestAgentSteerReportsAFailure(t *testing.T) {
	controller := &fakeAgentController{steerErr: errors.New("the agent is done")}
	tool := NewAgentSteer(controller)

	_, err := tool.Run(context.Background(), map[string]any{"handle": "agent-1", "message": "go"})
	if err == nil {
		t.Fatal("Run returned no error")
	}
	if !strings.Contains(err.Error(), "the agent is done") {
		t.Errorf("the error = %q, want it to carry the failure", err)
	}
}

func TestAgentWaitReturnsTheResult(t *testing.T) {
	controller := &fakeAgentController{waitResult: "the answer of the child"}
	tool := NewAgentWait(controller)

	out, err := tool.Run(context.Background(), map[string]any{"handle": "agent-1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "the answer of the child" {
		t.Errorf("the output = %q, want the result", out)
	}
	if controller.waitHandle != "agent-1" {
		t.Errorf("the wait handle = %q, want agent-1", controller.waitHandle)
	}
}

func TestAgentWaitReportsAFailure(t *testing.T) {
	controller := &fakeAgentController{waitErr: errors.New("the agent failed")}
	tool := NewAgentWait(controller)

	_, err := tool.Run(context.Background(), map[string]any{"handle": "agent-1"})
	if err == nil {
		t.Fatal("Run returned no error")
	}
	if !strings.Contains(err.Error(), "the agent failed") {
		t.Errorf("the error = %q, want it to carry the failure", err)
	}
}

func TestAgentCloseClosesTheAgent(t *testing.T) {
	controller := &fakeAgentController{}
	tool := NewAgentClose(controller)

	out, err := tool.Run(context.Background(), map[string]any{"handle": "agent-1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "closed agent-1" {
		t.Errorf("the output = %q, want closed agent-1", out)
	}
	if controller.closeHandle != "agent-1" {
		t.Errorf("the close handle = %q, want agent-1", controller.closeHandle)
	}

	controller.closeErr = errors.New("no such handle")
	if _, err := tool.Run(context.Background(), map[string]any{"handle": "agent-1"}); err == nil {
		t.Fatal("Run returned no error for a failed close")
	}
}

func TestAgentListRendersTheAgents(t *testing.T) {
	controller := &fakeAgentController{}
	tool := NewAgentList(controller)

	out, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "no background agents" {
		t.Errorf("the output = %q, want no background agents", out)
	}

	controller.infos = []AgentInfo{
		{ID: "agent-1", Agent: "reviewer", State: "working", Brief: "review the code"},
		{ID: "agent-2", Agent: "tester", State: "done", Brief: "run the tests"},
	}
	out, err = tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "agent-1 reviewer working review the code\nagent-2 tester done run the tests"
	if out != want {
		t.Errorf("the output = %q, want %q", out, want)
	}
}

func TestAgentToolsNeedTheirArguments(t *testing.T) {
	cases := []struct {
		name string
		tool Tool
		args map[string]any
		want string
	}{
		{name: "spawn without agent", tool: NewAgentSpawn(&fakeAgentController{}), args: map[string]any{"brief": "go"}, want: "agent"},
		{name: "spawn without brief", tool: NewAgentSpawn(&fakeAgentController{}), args: map[string]any{"agent": "reviewer"}, want: "brief"},
		{name: "spawn with an empty agent", tool: NewAgentSpawn(&fakeAgentController{}), args: map[string]any{"agent": "", "brief": "go"}, want: "agent"},
		{name: "steer without handle", tool: NewAgentSteer(&fakeAgentController{}), args: map[string]any{"message": "go"}, want: "handle"},
		{name: "steer without message", tool: NewAgentSteer(&fakeAgentController{}), args: map[string]any{"handle": "agent-1"}, want: "message"},
		{name: "wait without handle", tool: NewAgentWait(&fakeAgentController{}), args: map[string]any{}, want: "handle"},
		{name: "close without handle", tool: NewAgentClose(&fakeAgentController{}), args: map[string]any{}, want: "handle"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.tool.Run(context.Background(), tc.args); err == nil {
				t.Fatal("Run returned no error")
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error = %q, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestAgentToolsRefuseACanceledCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name string
		tool Tool
		args map[string]any
	}{
		{name: "agent_spawn", tool: NewAgentSpawn(&fakeAgentController{}), args: map[string]any{"agent": "r", "brief": "b"}},
		{name: "agent_steer", tool: NewAgentSteer(&fakeAgentController{}), args: map[string]any{"handle": "h", "message": "m"}},
		{name: "agent_wait", tool: NewAgentWait(&fakeAgentController{}), args: map[string]any{"handle": "h"}},
		{name: "agent_close", tool: NewAgentClose(&fakeAgentController{}), args: map[string]any{"handle": "h"}},
		{name: "agent_list", tool: NewAgentList(&fakeAgentController{}), args: map[string]any{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.tool.Run(ctx, tc.args); err == nil {
				t.Fatal("the canceled call was accepted")
			} else if !strings.Contains(err.Error(), "context canceled") {
				t.Errorf("the error = %q, want it to report the cancellation", err)
			}
		})
	}
}

func TestAgentToolsWithoutAControllerAreRefused(t *testing.T) {
	cases := []struct {
		name string
		tool Tool
		args map[string]any
	}{
		{name: "agent_spawn", tool: NewAgentSpawn(nil), args: map[string]any{"agent": "r", "brief": "b"}},
		{name: "agent_steer", tool: NewAgentSteer(nil), args: map[string]any{"handle": "h", "message": "m"}},
		{name: "agent_wait", tool: NewAgentWait(nil), args: map[string]any{"handle": "h"}},
		{name: "agent_close", tool: NewAgentClose(nil), args: map[string]any{"handle": "h"}},
		{name: "agent_list", tool: NewAgentList(nil), args: map[string]any{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.tool.Run(context.Background(), tc.args); err == nil {
				t.Fatal("Run returned no error without a controller")
			}
		})
	}
}

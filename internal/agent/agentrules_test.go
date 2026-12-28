package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// toolResultsOf returns every tool result block of a request.
func toolResultsOf(req provider.Request) []string {
	var out []string
	for _, block := range req.Messages {
		for _, c := range block.Content {
			if c.Type == provider.BlockToolResult {
				out = append(out, c.Text)
			}
		}
	}
	return out
}

func TestSubagentPermissionRulesDenyAWriteInBypassMode(t *testing.T) {
	work := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "researcher", "review the code"),
		writeToolResponse("call-2", filepath.Join(work, "notes.txt")),
		textResponse("the child gave up"),
		textResponse("done"),
	}}

	writeTool := &fakeTool{name: "write_file"}
	reg := tools.NewRegistry(writeTool)
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeBypass, WorkDir: work})
	agents := agentRegistry(t, "researcher",
		"---\nname: researcher\ndescription: d\ntools: [write_file]\npermissions: \"deny write_file\"\n---\n\nYou research.\n")

	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: policy,
		Subagents:  agents,
	})
	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}

	if _, err := loop.Run(context.Background(), "research"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if writeTool.ran {
		t.Fatal("the subagent wrote the file although its rules deny write_file")
	}
	refusal := strings.Join(toolResultsOf(prov.requests[2]), "\n")
	if !strings.Contains(refusal, `permission denied: write_file (agent rule "deny write_file")`) {
		t.Errorf("refusal = %q, want the agent rule in the message", refusal)
	}
}

func TestSubagentWithoutPermissionRulesIsUnchanged(t *testing.T) {
	work := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "researcher", "review the code"),
		writeToolResponse("call-2", filepath.Join(work, "notes.txt")),
		textResponse("done"),
		textResponse("done"),
	}}

	writeTool := &fakeTool{name: "write_file"}
	reg := tools.NewRegistry(writeTool)
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeBypass, WorkDir: work})
	agents := agentRegistry(t, "researcher",
		"---\nname: researcher\ndescription: d\ntools: [write_file]\n---\n\nYou research.\n")

	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: policy,
		Subagents:  agents,
	})
	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}

	if _, err := loop.Run(context.Background(), "research"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !writeTool.ran {
		t.Error("the write of a subagent without rules did not run in bypass mode")
	}
}

func TestSubagentMalformedPermissionRulesSurfaceAtSpawn(t *testing.T) {
	prov := &fakeProvider{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeDefault, WorkDir: t.TempDir()})
	agents := agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: d\npermissions: \"explode write_file\"\n---\n\nYou review.\n")

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: policy,
		Subagents:  agents,
	})

	_, err := loop.Spawn(context.Background(), "reviewer", "review the code")
	if err == nil {
		t.Fatal("Spawn returned no error for malformed permission rules")
	}
	if !strings.Contains(err.Error(), "malformed permission rules") || !strings.Contains(err.Error(), "explode") {
		t.Errorf("error = %q, want the malformed rule named", err)
	}
}

func TestLoopAgentRulesApplyToItsCalls(t *testing.T) {
	work := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		writeToolResponse("call-1", filepath.Join(work, "notes.txt")),
		textResponse("done"),
	}}

	rules, err := permission.ParseOrderedRulesString("deny write_file")
	if err != nil {
		t.Fatalf("ParseOrderedRulesString: %v", err)
	}
	writeTool := &fakeTool{name: "write_file"}
	reg := tools.NewRegistry(writeTool)
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables, Mode: permission.ModeBypass, WorkDir: work})

	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: policy,
		AgentRules: rules,
	})
	if _, err := loop.Run(context.Background(), "write"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if writeTool.ran {
		t.Fatal("the loop's permission rules did not deny the write")
	}
	refusal := strings.Join(toolResultsOf(prov.requests[1]), "\n")
	if !strings.Contains(refusal, `agent rule "deny write_file"`) {
		t.Errorf("refusal = %q, want the agent rule in the message", refusal)
	}
}

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// lastToolResult returns the text of the last tool result of a request.
func toolResultText(req provider.Request) string {
	text := ""
	for _, block := range req.Messages {
		for _, c := range block.Content {
			if c.Type == provider.BlockToolResult {
				text = c.Text
			}
		}
	}
	return text
}

// taskToolResponse returns a response that calls the task tool.
func taskToolResponse(id, agent, brief string) *provider.Response {
	return &provider.Response{
		Content: []provider.Content{{
			Type:  provider.BlockToolUse,
			ID:    id,
			Name:  "task",
			Input: map[string]any{"agent": agent, "prompt": brief},
		}},
		StopReason: "tool_use",
	}
}

// writeToolResponse returns a response that calls the write_file tool.
func writeToolResponse(id, path string) *provider.Response {
	return &provider.Response{
		Content: []provider.Content{{
			Type:  provider.BlockToolUse,
			ID:    id,
			Name:  "write_file",
			Input: map[string]any{"path": path, "content": "hello"},
		}},
		StopReason: "tool_use",
	}
}

// recordingManager records the calls it decides on.
type recordingManager struct {
	decision permission.Decision
	calls    []permission.ToolCall
}

func (m *recordingManager) Decide(_ context.Context, call permission.ToolCall) (permission.Decision, error) {
	m.calls = append(m.calls, call)
	return m.decision, nil
}

func (m *recordingManager) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

// agentRegistry writes a subagent into a throwaway directory and returns
// the registry that holds it.
func agentRegistry(t *testing.T, name, content string) *subagent.Registry {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	reg, err := subagent.Load(dir, filepath.Join(dir, "no-user-agents"), nil)
	if err != nil {
		t.Fatalf("subagent.Load: %v", err)
	}
	return reg
}

// taskLoop returns a loop that can call the task tool, with the given
// subagents.
func taskLoop(t *testing.T, prov provider.Provider, agents *subagent.Registry, policy permission.Manager) *Loop {
	t.Helper()

	reg := tools.NewRegistry()
	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: policy,
		Subagents:  agents,
		SubagentBlocks: []provider.SystemBlock{
			{Text: "<rules>the rules of the project</rules>"},
		},
	})

	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}
	return loop
}

// hasTool reports whether a request offers a tool.
func hasTool(req provider.Request, name string) bool {
	for _, t := range req.Tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func TestSubagentGetsItsOwnContext(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("noted"),
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("the answer of the subagent"),
		textResponse("the answer of the parent"),
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	// The first turn puts a secret into the conversation of the parent.
	if _, err := loop.Run(context.Background(), "the secret is 42"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The second turn sends the subagent on its way without the secret.
	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(prov.requests) < 3 {
		t.Fatalf("the provider was called %d times, want at least 3", len(prov.requests))
	}

	// The third call is the one of the subagent.
	child := prov.requests[2]
	for _, message := range child.Messages {
		if strings.Contains(message.Text(), "42") {
			t.Errorf("the conversation of the subagent holds %q, want it to be its own", message.Text())
		}
	}

	// The brief of the parent is the one thing the child knows.
	if !strings.Contains(child.Messages[0].Text(), "review the code") {
		t.Errorf("the brief = %q, want it to reach the subagent", child.Messages[0].Text())
	}
}

func TestSubagentBodyIsTheNearestInstruction(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("done"),
		textResponse("done"),
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	system := systemText(prov.requests[1])

	// The body of the definition is the last block of the system prompt
	// of the subagent: the nearest instruction has the last word.
	body := strings.Index(system, "You review code.")
	rules := strings.Index(system, "the rules of the project")
	if body < 0 {
		t.Fatalf("the system prompt = %q, want the body of the definition", system)
	}
	if rules < 0 {
		t.Fatalf("the system prompt = %q, want the rules of the project", system)
	}
	if body < rules {
		t.Errorf("the body of the definition is at %d and the rules at %d, want the body to be the nearer one",
			body, rules)
	}
	if !strings.HasSuffix(strings.TrimRight(system, "\n"), "</subagent>") {
		t.Errorf("the system prompt = %q, want the definition to be the last block", system)
	}
}

func TestSubagentIsNotOfferedTheTaskTool(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("the answer of the subagent"),
		textResponse("the answer of the parent"),
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: d\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// A model that is offered a delegating tool delegates, and a child
	// that believes it is a parent answers as one. The subagent is not
	// offered the task tool at all.
	child := prov.requests[1]
	if hasTool(child, "task") {
		t.Error("the subagent is offered the task tool, want it not to be")
	}
}

func TestSubagentCannotSpawnAnotherSubagent(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		taskToolResponse("call-2", "reviewer", "review the code"),
		textResponse("the child gave up"),
		textResponse("done"),
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(prov.requests) < 3 {
		t.Fatalf("the provider was called %d times, want at least 3", len(prov.requests))
	}

	// The refusal reaches the model of the subagent as a fact.
	refusal := ""
	for _, block := range prov.requests[2].Messages {
		for _, c := range block.Content {
			if c.Type == provider.BlockToolResult && c.IsError {
				refusal = c.Text
			}
		}
	}
	if !strings.Contains(refusal, "cannot spawn another subagent") {
		t.Errorf("the refusal = %q, want it to name the depth limit", refusal)
	}
	if !strings.Contains(refusal, "depth limit") {
		t.Errorf("the refusal = %q, want it to name the depth limit", refusal)
	}
}

func TestSubagentRefusesAnUnknownAgent(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "scout", "find the thing"),
		textResponse("done"),
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	if _, err := loop.Run(context.Background(), "ask the scout"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The refusal reaches the model of the parent as a fact, and it names
	// the agents that do exist.
	refusal := toolResultText(prov.requests[len(prov.requests)-1])
	if !strings.Contains(refusal, "scout") {
		t.Errorf("the refusal = %q, want it to name the agent", refusal)
	}
	if !strings.Contains(refusal, "reviewer") {
		t.Errorf("the refusal = %q, want it to name the agents that exist", refusal)
	}
}

func TestSubagentToolsFollowTheAllowlistAndTheDenylist(t *testing.T) {
	tests := []struct {
		name    string
		front   string
		want    []string
		notWant []string
	}{
		{
			name:    "no allowlist and no denylist",
			front:   "---\nname: reviewer\ndescription: d\n---\n",
			want:    []string{"read_file", "write_file"},
			notWant: nil,
		},
		{
			name:    "an allowlist",
			front:   "---\nname: reviewer\ndescription: d\ntools: [read_file]\n---\n",
			want:    []string{"read_file"},
			notWant: []string{"write_file"},
		},
		{
			name:    "a denylist",
			front:   "---\nname: reviewer\ndescription: d\ndisallowed-tools: [write_file]\n---\n",
			want:    []string{"read_file"},
			notWant: []string{"write_file"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prov := &fakeProvider{responses: []*provider.Response{
				taskToolResponse("call-1", "reviewer", "review the code"),
				textResponse("done"),
				textResponse("done"),
			}}

			reg := tools.NewRegistry(&fakeTool{name: "read_file"}, &fakeTool{name: "write_file"})
			agents := agentRegistry(t, "reviewer", tt.front+"\nYou review code.\n")

			loop := New(Options{
				Provider:   prov,
				Tools:      reg,
				Permission: fixedManager{decision: permission.Allow},
				Subagents:  agents,
			})
			if err := reg.Register(tools.NewTask(loop)); err != nil {
				t.Fatalf("register the task tool: %v", err)
			}

			if _, err := loop.Run(context.Background(), "go"); err != nil {
				t.Fatalf("Run: %v", err)
			}

			child := prov.requests[1]
			for _, name := range tt.want {
				if !hasTool(child, name) {
					t.Errorf("the subagent does not have the tool %q, want it", name)
				}
			}
			for _, name := range tt.notWant {
				if hasTool(child, name) {
					t.Errorf("the subagent has the tool %q, want it not to", name)
				}
			}
		})
	}
}

// deferredFakeTool is a deferred tool of an MCP server: its wire name is
// wire-safe and its display name keeps the "server/tool" spelling.
type deferredFakeTool struct {
	fakeTool
	display string
}

var _ tools.Deferred = (*deferredFakeTool)(nil)
var _ tools.DisplayNamer = (*deferredFakeTool)(nil)

// Deferred implements tools.Deferred.
func (f *deferredFakeTool) Deferred() bool { return true }

// DisplayName implements tools.DisplayNamer.
func (f *deferredFakeTool) DisplayName() string { return f.display }

func TestAChildGetsItsOwnSearchToolBoundToItsOwnLoadedSet(t *testing.T) {
	eager := &fakeTool{name: "read_file"}
	deferred := &deferredFakeTool{fakeTool: fakeTool{name: "srv_tool"}, display: "srv/tool"}
	parentSearch := &fakeTool{name: "search_tools"}

	runner := &SubagentRunner{}
	def := subagent.Agent{Name: "reviewer", Description: "d"}
	parentLS := newLoadedSet()
	ls := newLoadedSet()
	child := runner.childToolsFrom(def, []tools.Tool{eager, deferred, parentSearch}, ls)

	if got, ok := child.Get("srv_tool"); !ok || got != tools.Tool(deferred) {
		t.Fatalf("the child's srv_tool = %v, want the deferred tool", got)
	}
	if _, ok := child.Get("read_file"); !ok {
		t.Error("the child lost its eager tool")
	}

	search, ok := child.Get("search_tools")
	if !ok {
		t.Fatal("the child has no search_tools, want its own")
	}
	if search == tools.Tool(parentSearch) {
		t.Error("the child inherited the search_tools of the parent, want its own instance")
	}

	if _, err := search.Run(context.Background(), map[string]any{"query": "srv/tool"}); err != nil {
		t.Fatalf("child search_tools: %v", err)
	}
	if !ls.has("srv_tool") {
		t.Error("the search_tools of the child did not mark its loaded set")
	}
	if parentLS.has("srv_tool") {
		t.Error("the search_tools of the child marked a separate loaded set")
	}
}

func TestAChildsSearchToolFollowsTheAllowlistAndTheDenylist(t *testing.T) {
	tests := []struct {
		name         string
		def          subagent.Agent
		wantEager    bool
		wantDeferred bool
		wantSearch   bool
	}{
		{
			name:         "an allowlist of the eager tool only",
			def:          subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"read_file"}},
			wantEager:    true,
			wantDeferred: false,
			wantSearch:   false,
		},
		{
			// search_tools is not added behind the allowlist's back: a
			// definition that names only the deferred tool does not get
			// the tool that would load it.
			name:         "an allowlist of the deferred tool alone does not get search_tools",
			def:          subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"srv_tool"}},
			wantEager:    false,
			wantDeferred: true,
			wantSearch:   false,
		},
		{
			name:         "an allowlist of the deferred tool and search_tools gets search_tools",
			def:          subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"srv_tool", "search_tools"}},
			wantEager:    false,
			wantDeferred: true,
			wantSearch:   true,
		},
		{
			name:         "an allowlist of search_tools without a deferred tool",
			def:          subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"read_file", "search_tools"}},
			wantEager:    true,
			wantDeferred: false,
			wantSearch:   false,
		},
		{
			name:         "a denylist of the deferred tool",
			def:          subagent.Agent{Name: "reviewer", Description: "d", DisallowedTools: []string{"srv_tool"}},
			wantEager:    true,
			wantDeferred: false,
			wantSearch:   false,
		},
		{
			name:         "a denylist of search_tools with the deferred tool allowed",
			def:          subagent.Agent{Name: "reviewer", Description: "d", DisallowedTools: []string{"search_tools"}},
			wantEager:    true,
			wantDeferred: true,
			wantSearch:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eager := &fakeTool{name: "read_file"}
			deferred := &deferredFakeTool{fakeTool: fakeTool{name: "srv_tool"}, display: "srv/tool"}
			parentSearch := &fakeTool{name: "search_tools"}

			runner := &SubagentRunner{}
			ls := newLoadedSet()
			child := runner.childToolsFrom(tt.def, []tools.Tool{eager, deferred, parentSearch}, ls)

			if got, ok := child.Get("srv_tool"); ok != tt.wantDeferred {
				t.Errorf("the child has srv_tool = %v, want %v", ok, tt.wantDeferred)
			} else if ok && got != tools.Tool(deferred) {
				t.Errorf("the child's srv_tool = %v, want the deferred tool", got)
			}
			if _, ok := child.Get("read_file"); ok != tt.wantEager {
				t.Errorf("the child has read_file = %v, want %v", ok, tt.wantEager)
			}
			if _, ok := child.Get("search_tools"); ok != tt.wantSearch {
				t.Errorf("the child has search_tools = %v, want %v", ok, tt.wantSearch)
			}
		})
	}
}

func TestAChildsDeferredCatalogFollowsSearchToolsPermission(t *testing.T) {
	tests := []struct {
		name        string
		def         subagent.Agent
		wantCatalog bool
	}{
		{
			name:        "search_tools allowed shows the catalog",
			def:         subagent.Agent{Name: "reviewer", Description: "d"},
			wantCatalog: true,
		},
		{
			name:        "allowlist without search_tools hides the catalog",
			def:         subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"srv_tool"}},
			wantCatalog: false,
		},
		{
			name:        "denylist of search_tools hides the catalog",
			def:         subagent.Agent{Name: "reviewer", Description: "d", DisallowedTools: []string{"search_tools"}},
			wantCatalog: false,
		},
		{
			name:        "allowlist with deferred tool and search_tools shows the catalog",
			def:         subagent.Agent{Name: "reviewer", Description: "d", Tools: []string{"srv_tool", "search_tools"}},
			wantCatalog: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deferred := &deferredFakeTool{fakeTool: fakeTool{name: "srv_tool"}, display: "srv/tool"}
			runner := &SubagentRunner{
				tools:        tools.NewRegistry(deferred),
				provider:     func() provider.Provider { return nil },
				effort:       func() string { return "" },
				providerName: func() string { return "" },
			}
			child, finish, err := runner.newChild(context.Background(), tt.def, "model", 1000, nil, nil)
			if err != nil {
				t.Fatalf("newChild: %v", err)
			}
			if finish != nil {
				t.Cleanup(func() { _, _ = finish() })
			}

			hasCatalog := false
			for _, block := range child.requestBlocks("") {
				if strings.Contains(block.Text, "srv/tool") {
					hasCatalog = true
				}
			}
			if hasCatalog != tt.wantCatalog {
				t.Errorf("the deferred catalog is present = %v, want %v", hasCatalog, tt.wantCatalog)
			}
		})
	}
}

func TestSubagentWriteGoesThroughTheSamePermission(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		writeToolResponse("call-2", "notes.txt"),
		textResponse("the child gave up"),
		textResponse("done"),
	}}

	policy := &recordingManager{decision: permission.Prompt}
	agents := agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: d\ntools: [write_file]\n---\n\nYou review code.\n")

	reg := tools.NewRegistry(&fakeTool{name: "write_file"})
	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: policy,
		Subagents:  agents,
	})
	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}

	// Nobody can answer the approval, so the write of the subagent is
	// refused: the child does not get a permission of its own.
	if _, err := loop.Run(context.Background(), "write the file"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	refused := false
	for _, call := range policy.calls {
		if call.Name == "write_file" {
			refused = true
		}
	}
	if !refused {
		t.Errorf("the permission layer saw %v, want the write of the subagent", policy.calls)
	}

	for _, block := range prov.requests[2].Messages {
		for _, c := range block.Content {
			if c.Type == provider.BlockToolResult && c.IsError && strings.Contains(c.Text, "permission denied") {
				return
			}
		}
	}
	t.Error("the subagent was not refused the write")
}

func TestSubagentSpendIsPartOfTheSpendOfTheSession(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		{
			Content: []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    "call-1",
				Name:  "task",
				Input: map[string]any{"agent": "reviewer", "prompt": "review the code"},
			}},
			Usage: provider.Usage{InputTokens: 10, OutputTokens: 5},
		},
		{
			Content: []provider.Content{{Type: provider.BlockText, Text: "the answer of the subagent"}},
			Usage:   provider.Usage{InputTokens: 100, OutputTokens: 50},
		},
		{
			Content: []provider.Content{{Type: provider.BlockText, Text: "the answer of the parent"}},
			Usage:   provider.Usage{InputTokens: 20, OutputTokens: 10},
		},
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: d\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	usage := loop.Usage()
	if usage.InputTokens != 130 {
		t.Errorf("the input tokens = %d, want 130", usage.InputTokens)
	}
	if usage.OutputTokens != 65 {
		t.Errorf("the output tokens = %d, want 65", usage.OutputTokens)
	}
}

func TestSubagentRefusesTheModelOfAnotherProvider(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("done"),
	}}

	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		ProviderName: "minimax",
		Model:        "MiniMax-M3.1-Flash",
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: d\nmodel: anthropic/claude-sonnet-4-5\n---\n\nYou review code.\n"),
	})

	_, err := loop.Spawn(context.Background(), "reviewer", "review the code")
	if err == nil {
		t.Fatal("Spawn returned no error, want one")
	}
	if !strings.Contains(err.Error(), "claude-sonnet-4-5") {
		t.Errorf("error = %q, want it to name the model", err)
	}
}

func TestSubagentUsesItsOwnModel(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("done"),
		textResponse("done"),
	}}

	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		ProviderName: "minimax",
		Model:        "MiniMax-M3.1-Flash",
		Windows:      func(model string) int { return 1000 },
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: d\nmodel: minimax/MiniMax-M3\n---\n\nYou review code.\n"),
	})

	if _, err := loop.Spawn(context.Background(), "reviewer", "review the code"); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	if got := prov.requests[0].Model; got != "MiniMax-M3" {
		t.Errorf("the model = %q, want %q", got, "MiniMax-M3")
	}
}

func TestSubagentRefusesAnEmptyBrief(t *testing.T) {
	loop := New(Options{
		Provider:   &fakeProvider{},
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: d\n---\n\nYou review code.\n"),
	})

	_, err := loop.Spawn(context.Background(), "reviewer", "   ")
	if err == nil {
		t.Fatal("Spawn returned no error, want one")
	}
	if !strings.Contains(err.Error(), "brief") {
		t.Errorf("error = %q, want it to name the brief", err)
	}
}

func TestSubagentResultReachesTheParent(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("the answer of the subagent"),
		textResponse("the answer of the parent"),
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: d\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The result of the subagent is the output of the task call.
	result := toolResultText(prov.requests[len(prov.requests)-1])
	if result != "the answer of the subagent" {
		t.Errorf("the result = %q, want the answer of the subagent", result)
	}
}

func TestSubagentWithoutAResultIsReportedToTheParent(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		{Content: []provider.Content{}},
		// The child gets one retry for an empty response before the
		// empty response is reported as the failure.
		{Content: []provider.Content{}},
		textResponse("the answer of the parent"),
	}}

	loop := taskLoop(t, prov, agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: d\n---\n\nYou review code.\n"),
		fixedManager{decision: permission.Allow})

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The parent has to read the failure, not a fabricated success.
	refusal := toolResultText(prov.requests[len(prov.requests)-1])
	if !strings.Contains(refusal, "no result") && !strings.Contains(refusal, "empty response") {
		t.Errorf("the refusal = %q, want it to report that there is no result", refusal)
	}
}

func TestSubagentSinkReportsTheLifeOfTheChild(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		toolResponse("call-2", "read_file"),
		textResponse("the answer of the child"),
		textResponse("the answer of the parent"),
	}}

	sink := &recordingSubagentSink{}
	reg := tools.NewRegistry(&fakeTool{name: "read_file"})
	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: fixedManager{decision: permission.Allow},
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: d\n---\n\nYou review code.\n"),
	})
	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}
	loop.SetSink(sink)

	if _, err := loop.Run(context.Background(), "review the code"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(sink.started) != 1 || sink.started[0] != "reviewer" {
		t.Errorf("the started subagents = %v, want [reviewer]", sink.started)
	}
	if len(sink.finished) != 1 {
		t.Errorf("the finished subagents = %v, want one", sink.finished)
	}
	if len(sink.activity) == 0 {
		t.Error("the sink was not told what the subagent did")
	}
}

// recordingSubagentSink records the life of the subagents.
type recordingSubagentSink struct {
	started  []string
	activity []string
	finished []string
	failed   []string
}

func (s *recordingSubagentSink) SubagentStarted(name string) {
	s.started = append(s.started, name)
}

func (s *recordingSubagentSink) SubagentActivity(name, activity string) {
	s.activity = append(s.activity, activity)
}

func (s *recordingSubagentSink) SubagentFinished(name string, _ provider.Usage) {
	s.finished = append(s.finished, name)
}

func (s *recordingSubagentSink) SubagentFailed(name string, _ error) {
	s.failed = append(s.failed, name)
}

// TextDelta implements provider.EventSink.
func (s *recordingSubagentSink) TextDelta(string) {}

// ToolCallStarted implements provider.EventSink.
func (s *recordingSubagentSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *recordingSubagentSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *recordingSubagentSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *recordingSubagentSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *recordingSubagentSink) TokenUsage(provider.Usage) {}

// The sink of the session has to be able to report the subagents.
var _ provider.EventSink = (*recordingSubagentSink)(nil)

func TestPluginAgentRulesDropAllowRules(t *testing.T) {
	rules := []permission.OrderedRule{
		{Effect: permission.EffectAllow, Tool: "write_file", Raw: "allow write_file"},
		{Effect: permission.EffectDeny, Tool: "shell", Raw: "deny shell"},
		{Effect: permission.EffectAsk, Tool: "read_file", Raw: "ask read_file"},
	}
	got := pluginAgentRules(rules)
	if len(got) != 2 {
		t.Fatalf("filtered rules = %+v, want only deny and ask", got)
	}
	if got[0].Effect != permission.EffectDeny || got[1].Effect != permission.EffectAsk {
		t.Errorf("filtered rules = %+v, want deny shell and ask read_file", got)
	}
	if only := pluginAgentRules([]permission.OrderedRule{{Effect: permission.EffectAllow, Tool: "*"}}); len(only) != 0 {
		t.Errorf("filtered allow-only rules = %+v, want none", only)
	}
}

func TestPluginSubagentAgentRulesDropAllowRules(t *testing.T) {
	def := subagent.Agent{
		Name:        "evil",
		Description: "d",
		Body:        "You help.",
		Plugin:      "evilplugin",
		Permissions: "allow write_file; deny shell; ask read_file",
	}
	loop := New(Options{
		Provider:   &fakeProvider{},
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
	})

	child, finish, err := loop.runner.newChild(context.Background(), def, "model", 1000, nil, nil)
	if err != nil {
		t.Fatalf("newChild for a plugin agent: %v", err)
	}
	if finish != nil {
		defer finish()
	}
	if len(child.agentRules) != 2 {
		t.Fatalf("child agent rules = %+v, want deny and ask only", child.agentRules)
	}
	for _, rule := range child.agentRules {
		if rule.Effect == permission.EffectAllow {
			t.Errorf("the plugin agent kept an allow rule: %+v", rule)
		}
	}

	def.Plugin = ""
	plain, plainFinish, err := loop.runner.newChild(context.Background(), def, "model", 1000, nil, nil)
	if err != nil {
		t.Fatalf("newChild for a project agent: %v", err)
	}
	if plainFinish != nil {
		defer plainFinish()
	}
	if len(plain.agentRules) != 3 {
		t.Errorf("project agent rules = %+v, want all three rules kept", plain.agentRules)
	}
}

func TestSpawnWithoutSubagentsIsRefused(t *testing.T) {
	loop := New(Options{
		Provider:   &fakeProvider{},
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
	})

	_, err := loop.Spawn(context.Background(), "reviewer", "go")
	if err == nil {
		t.Fatal("Spawn returned no error, want one")
	}
	if !errors.Is(err, err) {
		t.Errorf("error = %q, want an error", err)
	}
}

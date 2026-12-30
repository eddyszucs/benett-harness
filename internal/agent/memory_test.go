package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

func TestMemoryBlockPrecedenceInRequestBlocks(t *testing.T) {
	engine := newFactoryEngine(t, t.TempDir(), "attest-job", intentAttestFactory)
	if _, err := engine.Command("/factory attest-job"); err != nil {
		t.Fatalf("Command: %v", err)
	}

	loop := New(Options{
		SystemBlocks: []provider.SystemBlock{{Text: "static rules"}},
		MemoryBlock:  func() string { return "memory notes" },
		Factories:    engine,
	})

	// The static rules are the only system block; the memory, the
	// skill body and the playbook ride in the trailing block, in
	// that order (recollection first, the turn's instructions last).
	if len(loop.systemBlocks) != 1 || loop.systemBlocks[0].Text != "static rules" {
		t.Fatalf("system blocks = %+v, want the static rules alone", loop.systemBlocks)
	}
	texts := loop.trailingTexts("skill body")
	if len(texts) != 3 {
		t.Fatalf("trailing texts = %d, want 3: %q", len(texts), texts)
	}
	if !strings.Contains(texts[0], "memory notes") {
		t.Errorf("trailing 0 = %q, want the memory block first", texts[0])
	}
	if !strings.Contains(texts[1], "skill body") {
		t.Errorf("trailing 1 = %q, want the skill body after the memory", texts[1])
	}
	if !strings.Contains(texts[2], "<factory") {
		t.Errorf("trailing 2 = %q, want the factory playbook last", texts[2])
	}
}

func TestMemoryBlockIsReadPerCallAndOmittedWhenEmpty(t *testing.T) {
	block := "## Long-term memory\n\nNo emojis."
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("first"),
		textResponse("second"),
	}}
	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		SystemBlocks: []provider.SystemBlock{{Text: "static rules"}},
		MemoryBlock:  func() string { return block },
	})

	if _, err := loop.Run(context.Background(), "one"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("requests after the first turn = %d, want 1", len(prov.requests))
	}
	if !hasBlock(prov.requests[0], "No emojis.") {
		t.Errorf("the first request does not carry the memory block: %+v", prov.requests[0].SystemBlocks)
	}

	// /memory switched the memory off: the next request has no block.
	block = ""
	if _, err := loop.Run(context.Background(), "two"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("requests after the second turn = %d, want 2", len(prov.requests))
	}
	if len(prov.requests[1].SystemBlocks) != 1 {
		t.Errorf("the second request carries extra blocks after the memory went off: %+v",
			prov.requests[1].SystemBlocks)
	}
}

// hasBlock reports whether a request carries the text anywhere the
// model reads it: a system block or the trailing per-call block (the
// last text block appended to the conversation copy).
func hasBlock(req provider.Request, text string) bool {
	for _, block := range req.SystemBlocks {
		if strings.Contains(block.Text, text) {
			return true
		}
	}
	for _, msg := range req.Messages {
		for _, block := range msg.Content {
			if strings.Contains(block.Text, text) {
				return true
			}
		}
	}
	return false
}

func TestASubagentWithoutTheOptInGetsNoMemory(t *testing.T) {
	parentWrite := &fakeTool{name: "memory_write"}
	parentRead := &fakeTool{name: "memory_read"}
	parent := tools.NewRegistry(parentWrite, parentRead, &fakeTool{name: "read_file"})

	hook := &SubagentMemory{
		Block: func(agent string) string { return "child memory for " + agent },
		Tools: func(agent string) []tools.Tool {
			return []tools.Tool{&fakeTool{name: "memory_write"}, &fakeTool{name: "memory_read"}}
		},
	}

	agents := agentRegistry(t, "plain",
		"---\nname: plain\ndescription: does the small jobs\n---\n\nBody.\n")
	runner := &SubagentRunner{
		registry:       agents,
		tools:          parent,
		subagentMemory: hook,
	}
	plain, _ := agents.Get("plain")

	child := runner.childTools(plain)
	if _, ok := child.Get("memory_write"); ok {
		t.Error("a child without the opt-in received memory_write")
	}
	if _, ok := child.Get("memory_read"); ok {
		t.Error("a child without the opt-in received memory_read")
	}
	if _, ok := child.Get("read_file"); !ok {
		t.Error("the child lost its ordinary tools")
	}

	// Even a definition that allows the memory tools by name does not
	// inherit the main session's instances: no opt-in, no memory.
	allowing := agentsPlainWithTools(t, "memory_write, read_file")
	child = runner.childTools(allowing)
	if _, ok := child.Get("memory_write"); ok {
		t.Error("a child without the opt-in received the parent's memory_write through its allowlist")
	}
}

func agentsPlainWithTools(t *testing.T, allow string) subagent.Agent {
	t.Helper()
	agents := agentRegistry(t, "allowing",
		"---\nname: allowing\ndescription: d\ntools: ["+allow+"]\n---\n\nBody.\n")
	def, _ := agents.Get("allowing")
	return def
}

func TestASubagentOptInGetsItsOwnMemoryTools(t *testing.T) {
	parentWrite := &fakeTool{name: "memory_write"}
	parentRead := &fakeTool{name: "memory_read"}
	parent := tools.NewRegistry(parentWrite, parentRead)

	hook := &SubagentMemory{
		Block: func(agent string) string { return "child memory for " + agent },
		Tools: func(agent string) []tools.Tool {
			return []tools.Tool{&fakeTool{name: "memory_write"}, &fakeTool{name: "memory_read"}}
		},
	}

	agents := agentRegistry(t, "keeper",
		"---\nname: keeper\ndescription: keeps notes\nmemory: project\n---\n\nBody.\n")
	keeper, ok := agents.Get("keeper")
	if !ok || keeper.Memory != "project" {
		t.Fatalf("the agent did not parse the memory scope: %+v", keeper)
	}

	runner := &SubagentRunner{registry: agents, tools: parent, subagentMemory: hook}
	child := runner.childTools(keeper)

	gotWrite, ok := child.Get("memory_write")
	if !ok {
		t.Fatal("the opted-in child did not receive memory_write")
	}
	if gotWrite == tools.Tool(parentWrite) {
		t.Error("the child received the parent's memory_write instance")
	}
	gotRead, ok := child.Get("memory_read")
	if !ok {
		t.Fatal("the opted-in child did not receive memory_read")
	}
	if gotRead == tools.Tool(parentRead) {
		t.Error("the child received the parent's memory_read instance")
	}
}

func TestAnOptedInSubagentGetsItsOwnMemoryBlock(t *testing.T) {
	cases := []struct {
		name       string
		definition string
		wantMemory bool
	}{
		{
			name:       "opted in",
			definition: "---\nname: keeper\ndescription: keeps notes\nmemory: project\n---\n\nBody.\n",
			wantMemory: true,
		},
		{
			name:       "no opt-in",
			definition: "---\nname: keeper\ndescription: keeps notes\n---\n\nBody.\n",
			wantMemory: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agents := agentRegistry(t, "keeper", tc.definition)
			prov := &fakeProvider{responses: []*provider.Response{
				taskToolResponse("call-1", "keeper", "do the job"),
				textResponse("child done"),
				textResponse("parent done"),
			}}
			reg := tools.NewRegistry(
				&fakeTool{name: "memory_write"},
				&fakeTool{name: "memory_read"},
				&fakeTool{name: "read_file"},
			)
			loop := New(Options{
				Provider:       prov,
				Tools:          reg,
				Permission:     fixedManager{decision: permission.Allow},
				Subagents:      agents,
				SystemBlocks:   []provider.SystemBlock{{Text: "<rules>parent rules</rules>"}},
				SubagentBlocks: []provider.SystemBlock{{Text: "<rules>parent rules</rules>"}},
				SubagentMemory: &SubagentMemory{
					Block: func(agent string) string { return "child memory for " + agent },
					Tools: func(agent string) []tools.Tool {
						return []tools.Tool{&fakeTool{name: "memory_write"}, &fakeTool{name: "memory_read"}}
					},
				},
			})
			if err := reg.Register(tools.NewTask(loop)); err != nil {
				t.Fatalf("register task: %v", err)
			}

			if _, err := loop.Run(context.Background(), "delegate the job"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(prov.requests) != 3 {
				t.Fatalf("requests = %d, want parent, child, parent", len(prov.requests))
			}
			childRequest := prov.requests[1]
			gotBlock := hasBlock(childRequest, "child memory for keeper")
			if gotBlock != tc.wantMemory {
				t.Errorf("child memory block present = %v, want %v", gotBlock, tc.wantMemory)
			}
			gotTool := hasTool(childRequest, "memory_write")
			if gotTool != tc.wantMemory {
				t.Errorf("child memory_write offered = %v, want %v", gotTool, tc.wantMemory)
			}
			if !hasTool(childRequest, "read_file") {
				t.Error("the child lost its ordinary tools")
			}
		})
	}
}

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// intentAttestFactory is a playbook reached by intent whose closing step is
// the word of the model, which makes the stop check deterministic here.
const intentAttestFactory = `---
name: Attest job
description: A job whose closing step only the model can claim.
metadata:
  openfactories/scope: attest-job
  openfactories/stage: work
  openfactories/triggers:
    intent:
      - phrases: ["start the attest job"]
  openfactories/closing:
    - step: 2
      id: said-done
      attest: true
---

## Steps
1. Do the job.

## Closing steps
2. Say that the job is done.
`

// stateVerifyFactory is a playbook that starts on an edit of a source file
// and closes on the observation of that same call.
const stateVerifyFactory = `---
name: Edit job
description: A job that starts and closes on the edit of a source file.
metadata:
  openfactories/scope: edit-job
  openfactories/stage: work
  openfactories/triggers:
    state:
      - id: first-edit
        on: tool
        tools: [write_file]
        path: { include: ["src/**"] }
  openfactories/closing:
    - step: 2
      id: edit-observed
      verify: { on: tool, tools: [write_file] }
---

## Steps
1. Edit the file.

## Closing steps
2. The edit of a source file is observed.
`

// newFactoryEngine builds an engine with one factory in the user library
// and no project library.
func newFactoryEngine(t *testing.T, workDir, id, text string) *factories.Engine {
	t.Helper()

	global := t.TempDir()
	dir := filepath.Join(global, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, factories.FileName), []byte(text), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	engine, err := factories.New(factories.Options{
		SessionID: "test-session",
		WorkDir:   workDir,
		GlobalDir: global,
		StateDir:  t.TempDir(),
		Log:       func(level, message string) {},
	})
	if err != nil {
		t.Fatalf("factories.New: %v", err)
	}
	return engine
}

// lastBlock returns the last per-call text of a request: the
// trailing block when the request carries one (the factory playbook
// rides there, last), else the last system block.
func lastBlock(req provider.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		for j := len(req.Messages[i].Content) - 1; j >= 0; j-- {
			text := req.Messages[i].Content[j].Text
			if strings.Contains(text, "<factory") || strings.Contains(text, "skill") {
				return text
			}
		}
	}
	if len(req.SystemBlocks) == 0 {
		return ""
	}
	return req.SystemBlocks[len(req.SystemBlocks)-1].Text
}

func TestAnIntentMatchPutsThePlaybookOnTheFirstRequest(t *testing.T) {
	// The run is engaged from its activation, so the first answer is
	// reminded and the loop goes on: three answers close it as incomplete.
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("one"), textResponse("two"), textResponse("three"),
	}}
	engine := newFactoryEngine(t, t.TempDir(), "attest-job", intentAttestFactory)

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
	})

	if _, err := loop.Run(context.Background(), "please start the attest job"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) == 0 {
		t.Fatal("the prompt did not reach the model")
	}
	block := lastBlock(prov.requests[0])
	if !strings.Contains(block, `<factory id="attest-job"`) || !strings.Contains(block, `mode="intent"`) {
		t.Fatalf("the playbook is not in the request:\n%s", block)
	}
	if !strings.Contains(block, "Precedence: this block is part of the system prompt") {
		t.Error("the envelope is not in the request")
	}
}

func TestARunWithFactoryOriginSkipsIntentAndAttachments(t *testing.T) {
	workDir := t.TempDir()
	writeAttachmentFile(t, workDir, "notes.txt", []byte("the attachment body"))
	engine := newFactoryEngine(t, workDir, "attest-job", intentAttestFactory)

	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		WorkDir:    workDir,
		Factories:  engine,
	})

	prompt := "please start the attest job and read @notes.txt"
	if _, err := loop.RunWithOrigin(context.Background(), prompt, "factory"); err != nil {
		t.Fatalf("RunWithOrigin: %v", err)
	}
	if engine.HasActive() {
		t.Fatal("a factory-origin prompt was intent-matched and started a factory")
	}
	if len(prov.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(prov.requests))
	}
	if strings.Contains(lastBlock(prov.requests[0]), "<factory") {
		t.Errorf("the factory playbook reached the request:\n%s", lastBlock(prov.requests[0]))
	}
	content := prov.requests[0].Messages[0].Content
	if len(content) != 1 || content[0].Type != provider.BlockText || content[0].Text != prompt {
		t.Errorf("the user message = %+v, want the plain prompt without attachments", content)
	}

	tracePath := filepath.Join(t.TempDir(), "trace.jsonl")
	if _, err := engine.ExportTrace(tracePath); err != nil {
		t.Fatalf("ExportTrace: %v", err)
	}
	data, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatalf("read the trace: %v", err)
	}
	events, errs := factories.ParseTraceJSONL(string(data))
	if len(errs) > 0 {
		t.Fatalf("parse the trace: %v", errs)
	}
	origin := ""
	for _, event := range events {
		if event.Kind == factories.KindPrompt {
			origin, _ = event.Data["origin"].(string)
		}
	}
	if origin != "factory" {
		t.Errorf("recorded origin = %q, want factory", origin)
	}
}

func TestAFactoryCommandAnswersWithoutAModelCall(t *testing.T) {
	prov := &fakeProvider{}
	engine := newFactoryEngine(t, t.TempDir(), "attest-job", intentAttestFactory)

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
	})

	resp, err := loop.Run(context.Background(), "/factory status")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 0 {
		t.Fatalf("the command called the model %d times", len(prov.requests))
	}
	if !strings.Contains(resp.Text(), "No factory is active") {
		t.Errorf("the answer = %q", resp.Text())
	}
	if len(loop.Messages()) != 0 {
		t.Errorf("the command entered the conversation: %+v", loop.Messages())
	}
}

func TestAnExplicitLoadBecomesThePrompt(t *testing.T) {
	// The first two answers are reminded and the third closes the run as
	// incomplete; the order is what this test reads.
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("one"), textResponse("two"), textResponse("three"),
	}}
	engine := newFactoryEngine(t, t.TempDir(), "attest-job", intentAttestFactory)

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
	})

	if _, err := loop.Run(context.Background(), "/factory attest-job"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) == 0 {
		t.Fatal("the command did not reach the model")
	}
	messages := prov.requests[0].Messages
	if len(messages) == 0 || !strings.Contains(messages[0].Text(), "Continue with the attest-job factory") {
		t.Fatalf("the prompt of the command did not reach the model: %+v", messages)
	}
	if !strings.Contains(lastBlock(prov.requests[0]), `<factory id="attest-job"`) {
		t.Error("the loaded playbook is not injected")
	}
}

func TestAStateTriggerReachesTheCallAfterTheTool(t *testing.T) {
	workDir := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		{
			Content: []provider.Content{{
				Type: provider.BlockToolUse, ID: "call-1", Name: "write_file",
				Input: map[string]any{"path": filepath.Join(workDir, "src", "main.go")},
			}},
			StopReason: "tool_use",
		},
		textResponse("done"),
	}}
	writer := &fakeTool{name: "write_file"}

	engine := newFactoryEngine(t, workDir, "edit-job", stateVerifyFactory)
	registry := tools.NewRegistry(writer)

	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
	})

	if _, err := loop.Run(context.Background(), "do something ordinary"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("requests = %d", len(prov.requests))
	}
	if strings.Contains(lastBlock(prov.requests[0]), "<factories") {
		t.Fatal("the playbook was injected before the tool ran")
	}
	if !strings.Contains(lastBlock(prov.requests[1]), `<factory id="edit-job"`) {
		t.Fatalf("the playbook was not injected after the edit:\n%s", lastBlock(prov.requests[1]))
	}
	if engine.HasActive() {
		t.Error("the closed run is still active")
	}
}

// TestTurnCapClosesAnEngagedFactoryAtTurnEnd checks that the wrap-up turn
// still runs the factory stop check: a run whose closing step is observed
// closes as complete, and no reminder extends the run past the cap.
func TestTurnCapClosesAnEngagedFactoryAtTurnEnd(t *testing.T) {
	workDir := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		{
			Content: []provider.Content{{
				Type: provider.BlockToolUse, ID: "call-1", Name: "write_file",
				Input: map[string]any{"path": filepath.Join(workDir, "src", "main.go")},
			}},
			StopReason: "tool_use",
		},
		textResponse("done"),
	}}
	engine := newFactoryEngine(t, workDir, "edit-job", stateVerifyFactory)
	sink := &recordingSink{}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(&fakeTool{name: "write_file"}),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
		Sink:       sink,
		MaxTurns:   2,
	})

	resp, err := loop.Run(context.Background(), "do something ordinary")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "done" {
		t.Errorf("text = %q, want done", resp.Text())
	}
	if len(prov.requests) != 2 {
		t.Fatalf("the provider was called %d times, want 2: the reminder must not extend the cap", len(prov.requests))
	}
	if len(prov.requests[1].Tools) != 0 {
		t.Errorf("the final turn offers %d tools, want none", len(prov.requests[1].Tools))
	}
	if engine.HasActive() {
		t.Error("the engaged factory is still active: TurnEnd did not run on the wrap-up turn")
	}
	if len(sink.notices) != 1 || !strings.Contains(sink.notices[0], "turn limit reached (2 turns)") {
		t.Errorf("notices = %v, want one turn-limit notice", sink.notices)
	}
}

func TestTheStopCheckReminderContinuesTheTurn(t *testing.T) {
	workDir := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("I am done"),
		{
			Content: []provider.Content{{
				Type: provider.BlockToolUse, ID: "call-1", Name: "factory_step",
				Input: map[string]any{"factory": "attest-job", "step": float64(2), "status": "attested",
					"note": "the job is done"},
			}},
			StopReason: "tool_use",
		},
		textResponse("Confirmed."),
	}}

	engine := newFactoryEngine(t, workDir, "attest-job", intentAttestFactory)
	step := tools.NewFactoryStep(engine)
	registry := tools.NewRegistry(step)

	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
	})

	resp, err := loop.Run(context.Background(), "please start the attest job")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "Confirmed." {
		t.Errorf("the final answer = %q", resp.Text())
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3 (answer, reminder, confirmation)", len(prov.requests))
	}

	second := prov.requests[1]
	found := false
	for _, message := range second.Messages {
		if message.Role == provider.RoleUser && strings.Contains(message.Text(), "Factories stop check") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the reminder did not reach the model: %+v", second.Messages)
	}

	offered := false
	for _, definition := range second.Tools {
		if definition.Name == "factory_step" {
			offered = true
		}
	}
	if !offered {
		t.Error("factory_step is not offered while a factory is active")
	}
	if engine.HasActive() {
		t.Error("the run is still active after its closing step was attested")
	}
}

func TestASubagentIsNeverInjected(t *testing.T) {
	workDir := t.TempDir()
	engine := newFactoryEngine(t, workDir, "attest-job", intentAttestFactory)

	command, err := engine.Command("/factory attest-job")
	if err != nil || command.Prompt == "" {
		t.Fatalf("the explicit load: %+v, %v", command, err)
	}

	prov := &fakeProvider{responses: []*provider.Response{textResponse("child answer")}}
	child := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
		Delegated:  true,
	})

	if _, err := child.Run(context.Background(), "do a small thing"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("requests = %d", len(prov.requests))
	}
	if strings.Contains(lastBlock(prov.requests[0]), "<factories") {
		t.Fatalf("the child was injected:\n%s", lastBlock(prov.requests[0]))
	}
	if len(child.Messages()) != 2 {
		t.Errorf("the child has %d messages", len(child.Messages()))
	}
}

func TestAFactoryCommandIsNotASkill(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	engine := newFactoryEngine(t, t.TempDir(), "attest-job", intentAttestFactory)

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Factories:  engine,
	})
	if _, err := loop.Run(context.Background(), "/factory list"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 0 {
		t.Fatal("the command called the model")
	}
}

func TestASubagentDoesNotReceiveTheFactoryTools(t *testing.T) {
	workDir := t.TempDir()
	engine := newFactoryEngine(t, workDir, "attest-job", intentAttestFactory)
	if _, err := engine.Command("/factory attest-job"); err != nil {
		t.Fatalf("Command: %v", err)
	}

	registry := tools.NewRegistry(
		tools.NewFactoryStep(engine),
		tools.NewFactoryShow(engine),
		tools.NewFactoryBrief(engine),
		&fakeTool{name: "write_file"},
	)
	agents := agentRegistry(t, "worker", "---\nname: worker\ndescription: does the small jobs\n---\n\nBody.\n")
	def, ok := agents.Get("worker")
	if !ok {
		t.Fatal("the worker definition is not in the registry")
	}
	runner := &SubagentRunner{registry: agents, tools: registry}

	// A definition without an allowlist gets every tool of the session,
	// except the ones the parent keeps for itself.
	child := runner.childTools(def)
	for _, name := range child.Names() {
		switch name {
		case "factory_step", "factory_show", "factory_brief":
			t.Errorf("the child was given %s", name)
		}
	}
	if _, ok := child.Get("write_file"); !ok {
		t.Error("the child lost the ordinary tools as well")
	}
}

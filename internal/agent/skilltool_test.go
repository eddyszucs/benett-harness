package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// guardedSkillRegistry is a registry with one skill the user may not invoke
// by /name and that allows only the fake_tool call.
func guardedSkillRegistry(t *testing.T) *skills.Registry {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		skillDir := filepath.Join(dir, name)
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillDir, skills.FileName), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("guarded", "---\nname: guarded\ndescription: a guarded procedure\nuser-invocable: false\nallowed-tools: [fake_tool]\n---\n\nGUARDED BODY MARKER: do the guarded thing\n")
	write("open", "---\nname: open\ndescription: an open procedure\n---\n\nOPEN BODY MARKER\n")
	write("narrow", "---\nname: narrow\ndescription: a narrow procedure\nallowed-tools: [other_tool]\n---\n\nNARROW BODY MARKER\n")
	reg, err := skills.Load(dir, filepath.Join(dir, "no-user-skills"))
	if err != nil {
		t.Fatalf("skills.Load: %v", err)
	}
	return reg
}

// requestText flattens a request: system blocks and every message text.
func requestText(req provider.Request) string {
	var b strings.Builder
	b.WriteString(req.SystemText())
	for _, msg := range req.Messages {
		b.WriteString(msg.Text())
		for _, content := range msg.Content {
			b.WriteString(content.Text)
		}
	}
	return b.String()
}

// skillLoop builds a loop whose registry holds the skill tool bound to the
// loop itself, the way the composition root wires it.
func skillLoop(prov provider.Provider, reg *skills.Registry, recorder *recordingRecorder, extra ...tools.Tool) (*Loop, *fakeTool, *fakeTool) {
	allowed := &fakeTool{name: "fake_tool"}
	other := &fakeTool{name: "other_tool"}
	registry := tools.NewRegistry(append([]tools.Tool{allowed, other}, extra...)...)
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   recorder,
		Skills:     reg,
		SystemBlocks: []provider.SystemBlock{
			{Text: "static rules", Cacheable: true},
			{Text: "dynamic env"},
		},
	})
	if err := registry.Register(tools.NewSkill(loop)); err != nil {
		panic(err)
	}
	return loop, allowed, other
}

func TestSkillToolActivatesIntoNextRequestOnly(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "skill", map[string]any{"name": "guarded", "arguments": "go"}),
		toolUseResponse("call-2", "other_tool", map[string]any{}),
		toolUseResponse("call-3", "fake_tool", map[string]any{}),
		textResponse("done"),
	}}
	recorder := &recordingRecorder{}
	loop, allowed, other := skillLoop(prov, guardedSkillRegistry(t), recorder)

	if _, err := loop.Run(context.Background(), "do the task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 4 {
		t.Fatalf("the model was called %d times, want 4", len(prov.requests))
	}

	// The body is absent from the first request and present from the
	// second on, in the trailing per-call texts.
	if strings.Contains(requestText(prov.requests[0]), "GUARDED BODY MARKER") {
		t.Errorf("the first request already carried the skill body")
	}
	for i, req := range prov.requests[1:] {
		if !strings.Contains(requestText(req), "GUARDED BODY MARKER") {
			t.Errorf("request %d did not carry the skill body:\n%s", i+2, requestText(req))
		}
	}

	// The static system blocks are byte-identical on every request.
	wantSystem := prov.requests[0].SystemText()
	for i, req := range prov.requests[1:] {
		if req.SystemText() != wantSystem {
			t.Errorf("request %d changed the static system blocks", i+2)
		}
	}

	// The tool result of the activation carries the note, never the body:
	// the body rides in the trailing block of the same request, which is
	// a separate content block from the tool result.
	toolText := ""
	for _, msg := range prov.requests[1].Messages {
		for _, content := range msg.Content {
			if content.Type == provider.BlockToolResult {
				toolText += content.Text
			}
		}
	}
	if !strings.Contains(toolText, "activated") || strings.Contains(toolText, "GUARDED BODY MARKER") {
		t.Errorf("the activation result = %q, want a confirmation without the body", toolText)
	}

	// The allowed-tools of the skill binds: other_tool was refused by the
	// gate and never ran; the allowed tool ran.
	if other.ran {
		t.Errorf("other_tool ran although the invoked skill does not allow it")
	}
	if !allowed.ran {
		t.Errorf("fake_tool did not run although the invoked skill allows it")
	}
	if !strings.Contains(requestText(prov.requests[2]), "allows only fake_tool") {
		t.Errorf("the refusal of other_tool did not name the restriction:\n%s", requestText(prov.requests[2]))
	}

	// The invocation is recorded by name.
	found := false
	for _, ev := range recorder.events {
		if ev.Type == session.EventSkillInvocation && ev.Skill != nil && ev.Skill.Name == "guarded" {
			found = true
		}
	}
	if !found {
		t.Errorf("no skill-invocation event for guarded was recorded: %v", recorder.events)
	}
}

func TestSkillToolUnknownNameAndDuplicate(t *testing.T) {
	recorder := &recordingRecorder{}
	prov := &scriptedProvider{}
	loop, _, _ := skillLoop(prov, guardedSkillRegistry(t), recorder)

	if _, err := loop.ActivateSkill("nosuch", ""); err == nil || !strings.Contains(err.Error(), "no skill named") {
		t.Errorf("ActivateSkill(nosuch) error = %v, want the available names", err)
	}
	if _, err := loop.ActivateSkill("guarded", ""); err != nil {
		t.Fatalf("ActivateSkill(guarded): %v", err)
	}
	note, err := loop.ActivateSkill("guarded", "")
	if err != nil {
		t.Fatalf("second ActivateSkill(guarded): %v", err)
	}
	if !strings.Contains(note, "already active") {
		t.Errorf("second activation note = %q, want already-active", note)
	}
	if got := len(loop.invokedSkillTexts("")); got != 1 {
		t.Errorf("invoked blocks = %d, want 1", got)
	}
	count := 0
	for _, ev := range recorder.events {
		if ev.Type == session.EventSkillInvocation {
			count++
		}
	}
	if count != 1 {
		t.Errorf("invocation events = %d, want 1", count)
	}
}

func TestSkillToolResumeRestoresBody(t *testing.T) {
	reg := guardedSkillRegistry(t)
	prov := &scriptedProvider{responses: []*provider.Response{textResponse("back")}}
	loop, _, _ := skillLoop(prov, reg, &recordingRecorder{})
	loop.Restore(History{InvokedSkills: []InvokedSkill{{Name: "guarded", Via: "tool"}, {Name: "vanished", Via: "tool"}}})

	if _, err := loop.Run(context.Background(), "continue"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want 1", len(prov.requests))
	}
	if !strings.Contains(requestText(prov.requests[0]), "GUARDED BODY MARKER") {
		t.Errorf("the resumed request did not carry the restored body:\n%s", requestText(prov.requests[0]))
	}
	if refusal := loop.skillToolRefusal("other_tool"); !strings.Contains(refusal, "allows only fake_tool") {
		t.Errorf("restored restriction = %q, want it to bind other_tool", refusal)
	}
}

func TestSkillToolHiddenFromSubagents(t *testing.T) {
	// The declaration excludes the tool from every child registry; the
	// loop of a child refuses the activation outright as well.
	policy, declared := tools.PolicyOf(tools.NewSkill(nil))
	if !declared || policy.Subagent != tools.SubagentExcluded {
		t.Fatalf("skill policy = %+v declared=%v, want SubagentExcluded", policy, declared)
	}

	loop := New(Options{
		Provider:  &scriptedProvider{},
		Tools:     tools.NewRegistry(),
		Skills:    guardedSkillRegistry(t),
		Delegated: true,
	})
	if _, err := loop.ActivateSkill("guarded", ""); err == nil {
		t.Errorf("a delegated loop activated a skill, want a refusal")
	}
}

func TestSlashSkillStillRefusesNonUserInvocable(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{textResponse("done")}}
	loop, _, _ := skillLoop(prov, guardedSkillRegistry(t), &recordingRecorder{})

	_, err := loop.Run(context.Background(), "/guarded do it")
	if err == nil || !strings.Contains(err.Error(), `cannot be invoked by the user`) {
		t.Fatalf("Run(/guarded) error = %v, want the user-invocable refusal", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times for a refused /name, want 0", len(prov.requests))
	}
}

func TestSkillRestrictionRefusesSkillItselfAndIntersects(t *testing.T) {
	loop, _, _ := skillLoop(&scriptedProvider{}, guardedSkillRegistry(t), &recordingRecorder{})

	if _, err := loop.ActivateSkill("guarded", ""); err != nil {
		t.Fatalf("ActivateSkill(guarded): %v", err)
	}
	// No exemption: the skill tool itself is refused while restricted,
	// so a restricted skill cannot be widened from inside.
	if refusal := loop.skillToolRefusal("skill"); refusal == "" {
		t.Errorf("the skill tool was permitted under a restriction that does not list it")
	}
	if refusal := loop.skillToolRefusal("fake_tool"); refusal != "" {
		t.Errorf("the allowed tool was refused: %q", refusal)
	}

	// A second restricting skill narrows to the intersection (here:
	// empty), never widens to the union.
	if _, err := loop.ActivateSkill("narrow", ""); err != nil {
		t.Fatalf("ActivateSkill(narrow): %v", err)
	}
	if refusal := loop.skillToolRefusal("fake_tool"); !strings.Contains(refusal, "allow no tool calls") {
		t.Errorf("intersection refusal = %q, want the empty-intersection refusal", refusal)
	}
}

func TestSkillResumeByNameDoorImposesNoRestriction(t *testing.T) {
	loop, _, _ := skillLoop(&scriptedProvider{}, guardedSkillRegistry(t), &recordingRecorder{})
	loop.Restore(History{InvokedSkills: []InvokedSkill{{Name: "guarded", Via: "name"}}})

	texts := loop.invokedSkillTexts("")
	if len(texts) != 1 || !strings.Contains(texts[0], "GUARDED BODY MARKER") {
		t.Fatalf("restored texts = %v, want the guarded body", texts)
	}
	if strings.Contains(texts[0], "reloaded by name") || strings.Contains(texts[0], "loaded by the skill tool") {
		t.Errorf("a /name restore carried a tool-door provenance note: %q", texts[0])
	}
	if refusal := loop.skillToolRefusal("other_tool"); refusal != "" {
		t.Errorf("a /name restore imposed a restriction it never had live: %q", refusal)
	}
	// Every block carries its own leading separator, so it cannot glue
	// onto the state block that precedes it after a compaction.
	if !strings.HasPrefix(texts[0], "\n") {
		t.Errorf("the invoked block does not start with its separator: %q", texts[0][:20])
	}
}

func TestInvokedSkillsClearedByReset(t *testing.T) {
	loop, _, _ := skillLoop(&scriptedProvider{}, guardedSkillRegistry(t), &recordingRecorder{})
	if _, err := loop.ActivateSkill("guarded", ""); err != nil {
		t.Fatalf("ActivateSkill(guarded): %v", err)
	}
	loop.Reset()
	if texts := loop.invokedSkillTexts(""); len(texts) != 0 {
		t.Errorf("invoked skills survived Reset: %v", texts)
	}
	if refusal := loop.skillToolRefusal("other_tool"); refusal != "" {
		t.Errorf("the restriction survived Reset: %q", refusal)
	}
}

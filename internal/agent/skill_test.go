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

// skillRegistry writes a skill into a throwaway directory and returns the
// registry that holds it.
func skillRegistry(t *testing.T, name, content string) *skills.Registry {
	t.Helper()

	dir := t.TempDir()
	skillDir := filepath.Join(dir, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, skills.FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	reg, err := skills.Load(dir, filepath.Join(dir, "no-user-skills"))
	if err != nil {
		t.Fatalf("skills.Load: %v", err)
	}
	return reg
}

// userMessage returns the text of the first message of a request.
func userMessage(req provider.Request) string {
	if len(req.Messages) == 0 {
		return ""
	}
	return req.Messages[0].Text()
}

// systemText returns the whole system prompt of a request.
func systemText(req provider.Request) string {
	return req.SystemText()
}

// trailingTextOf returns the trailing per-call block of a request:
// the last text block of the last message (appended into the last
// user message or as a new user message after the conversation).
func trailingTextOf(req provider.Request) string {
	if len(req.Messages) == 0 {
		return ""
	}
	last := req.Messages[len(req.Messages)-1]
	if len(last.Content) == 0 {
		return ""
	}
	return last.Content[len(last.Content)-1].Text
}

func TestLoopInjectsTheBodyOfTheSkill(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\n---\n\nLook at every hunk.\n"),
	})

	if _, err := loop.Run(context.Background(), "/review focus on the parser"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once", len(prov.requests))
	}

	// The body of the skill and the arguments of the command reach
	// the model in the trailing per-call block of the turn, after
	// the user's message; the system prompt carries neither.
	trailing := trailingTextOf(prov.requests[0])
	if !strings.Contains(trailing, "Look at every hunk.") {
		t.Errorf("the trailing block = %q, want the body of the skill", trailing)
	}
	if !strings.Contains(trailing, "<arguments>focus on the parser</arguments>") {
		t.Errorf("the trailing block = %q, want the arguments of the command", trailing)
	}
	system := systemText(prov.requests[0])
	if strings.Contains(system, "Look at every hunk.") {
		t.Errorf("the system prompt = %q, want no skill body in it", system)
	}

	// Nothing else of the skill reaches the model: the frontmatter is
	// not an instruction.
	if strings.Contains(trailing, "description:") {
		t.Errorf("the trailing block = %q, want no frontmatter in it", trailing)
	}

	// The message of the user stays what the user typed: the skill
	// rides in its own trailing block after it.
	content := prov.requests[0].Messages[0].Content
	if len(content) == 0 || content[0].Text != "/review focus on the parser" {
		t.Errorf("the user block = %+v, want the prompt as typed first", content)
	}
}

func TestLoopLeavesTheSystemPromptAloneWithoutASkill(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\n---\n\nLook at every hunk.\n"),
	})

	if _, err := loop.Run(context.Background(), "review the parser"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if system := systemText(prov.requests[0]); strings.Contains(system, "Look at every hunk.") {
		t.Errorf("the system prompt = %q, want no skill in it", system)
	}
	if text := userMessage(prov.requests[0]); text != "review the parser" {
		t.Errorf("the message = %q, want it untouched", text)
	}
}

func TestLoopRefusesAnUnknownSkill(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\n---\n\nLook at every hunk.\n"),
	})

	_, err := loop.Run(context.Background(), "/deploy")
	if err == nil {
		t.Fatal("Run returned no error, want one")
	}
	if !strings.Contains(err.Error(), "deploy") {
		t.Errorf("error = %q, want it to name the skill", err)
	}

	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want it not called at all", len(prov.requests))
	}
}

func TestLoopRecordsWhatTheModelSaw(t *testing.T) {
	store, writer := testStore(t)

	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   writer,
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\n---\n\nLook at every hunk.\n"),
	})

	if _, err := loop.Run(context.Background(), "/review now"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	writer.Close("test")

	transcript, err := store.Open(loopID(t, store))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	var blocks []string
	for _, ev := range transcript.Events {
		if ev.Type == session.EventUserMessage && ev.Message != nil {
			blocks = ev.Message.Blocks
		}
	}
	if len(blocks) != 1 {
		t.Fatalf("the transcript holds %d user blocks, want one: %v", len(blocks), blocks)
	}
	if blocks[0] != "/review now" {
		t.Errorf("the transcript holds %q, want the words of the user", blocks[0])
	}
}

func TestLoopUsesTheModelOfTheSkill(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		Model:        "MiniMax-M3.1-Flash",
		ProviderName: "minimax",
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\nmodel: minimax/MiniMax-M3\n---\n\nLook at every hunk.\n"),
	})

	if _, err := loop.Run(context.Background(), "/review now"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := prov.requests[0].Model; got != "MiniMax-M3" {
		t.Errorf("the model = %q, want %q", got, "MiniMax-M3")
	}
}

func TestLoopRefusesTheModelOfAnotherProvider(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		Model:        "MiniMax-M3.1-Flash",
		ProviderName: "minimax",
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\nmodel: anthropic/claude-sonnet-4-5\n---\n\nLook at every hunk.\n"),
	})

	_, err := loop.Run(context.Background(), "/review now")
	if err == nil {
		t.Fatal("Run returned no error, want one")
	}
	if !strings.Contains(err.Error(), "claude-sonnet-4-5") {
		t.Errorf("error = %q, want it to name the model", err)
	}
}

// TestTheLoopRecordsTheSkillThatWasInvoked checks that the transcript keeps
// the name of the skill that was invoked: the body of a skill is part of
// the system prompt of the turn and the transcript holds the conversation
// and not the system prompt.
func TestTheLoopRecordsTheSkillThatWasInvoked(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\n---\n\nLook at every hunk.\n"),
	})

	if _, err := loop.Run(context.Background(), "/review focus on the parser"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var names []string
	for _, ev := range store.events {
		if ev.Type == session.EventSkillInvocation && ev.Skill != nil {
			names = append(names, ev.Skill.Name)
		}
	}

	if len(names) != 1 || names[0] != "review" {
		t.Fatalf("the transcript holds the skills %v, want [review]", names)
	}
}

// TestTheLoopRecordsNoSkillForAPlainMessage checks that a message that is
// not a command records nothing.
func TestTheLoopRecordsNoSkillForAPlainMessage(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}

	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: Review a diff\n---\n\nLook at every hunk.\n"),
	})

	if _, err := loop.Run(context.Background(), "just a question"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, ev := range store.events {
		if ev.Type == session.EventSkillInvocation {
			t.Fatal("a plain message recorded the invocation of a skill")
		}
	}
}

// recordingRecorder keeps the events of a session in memory.
type recordingRecorder struct {
	events []session.Event
}

// Record implements Recorder.
func (r *recordingRecorder) Record(ev session.Event) error {
	r.events = append(r.events, ev)
	return nil
}

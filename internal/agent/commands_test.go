package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// commandRegistry writes a command into a throwaway directory and returns
// the registry that holds it.
func commandRegistry(t *testing.T, name, content string) *commands.Registry {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := commands.Load(dir, filepath.Join(dir, "no-user-commands"))
	if err != nil {
		t.Fatalf("commands.Load: %v", err)
	}
	return reg
}

// fakeShell returns a shell runner that records its calls and returns the
// given output and error.
func fakeShell(calls *[]string, output string, err error) ShellRunner {
	return func(_ context.Context, _, command string) (string, error) {
		if calls != nil {
			*calls = append(*calls, command)
		}
		return output, err
	}
}

func TestExpandSubstitutesArguments(t *testing.T) {
	tests := []struct {
		name string
		body string
		args string
		want string
	}{
		{"all arguments", "A=$ARGUMENTS", "one two three", "A=one two three"},
		{"positional", "$1/$2/$3", "one two", "one/two/"},
		{"missing word is empty", "[$2]", "one", "[]"},
		{"double dollar", "cost: $$5", "x", "cost: $5"},
		{"single digit positional", "$10", "a b", "a0"},
		{"unknown variable stays literal", "$foo $0 $", "a", "$foo $0 $"},
		{"ARGUMENTS prefix of a word", "$ARGUMENTSX $ARGUMENTS.md", "a", "$ARGUMENTSX a.md"},
		{"quoted words", "$1|$2|$3", `"two words" 'single quoted' three\ four`, "two words|single quoted|three four"},
		{"empty quoted word", "[$1][$2]", `"" x`, "[][x]"},
		{"no arguments", "$ARGUMENTS/$1", "", "/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := commands.Command{Name: "ship", Body: tt.body}
			got, err := expandWith(context.Background(), t.TempDir(), cmd, tt.args, fakeShell(nil, "", nil))
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			if got != tt.want {
				t.Errorf("expanded = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExpandRejectsAnUnmatchedQuote(t *testing.T) {
	for _, args := range []string{`"unclosed`, `'unclosed`} {
		t.Run(args, func(t *testing.T) {
			cmd := commands.Command{Name: "ship", Body: "Check $1"}
			_, err := expandWith(context.Background(), t.TempDir(), cmd, args, fakeShell(nil, "", nil))
			if err == nil {
				t.Fatal("expand returned no error for an unmatched quote")
			}
			if !strings.Contains(err.Error(), "unmatched") {
				t.Errorf("error = %q, want it to name the unmatched quote", err)
			}
			if !strings.Contains(err.Error(), "command /ship") {
				t.Errorf("error = %q, want it to name the command", err)
			}
		})
	}
}

func TestExpandRunsShellBlocks(t *testing.T) {
	var calls []string
	cmd := commands.Command{Name: "ship", Body: "before\n!`echo hi`\nafter\n"}

	got, err := expandWith(context.Background(), t.TempDir(), cmd, "", fakeShell(&calls, "hi\n", nil))
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if got != "before\nhi\nafter" {
		t.Errorf("expanded = %q, want the output spliced in place of the block", got)
	}
	if len(calls) != 1 || calls[0] != "echo hi" {
		t.Errorf("shell calls = %v, want [echo hi]", calls)
	}
}

func TestExpandRunsEveryShellBlockInOrder(t *testing.T) {
	var calls []string
	outputs := []string{"one\n", "two\n"}
	run := func(_ context.Context, _, command string) (string, error) {
		calls = append(calls, command)
		return outputs[len(calls)-1], nil
	}

	cmd := commands.Command{Name: "ship", Body: "!`first` and !`second`"}
	got, err := expandWith(context.Background(), t.TempDir(), cmd, "", run)
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if got != "one and two" {
		t.Errorf("expanded = %q, want %q", got, "one and two")
	}
	if strings.Join(calls, ",") != "first,second" {
		t.Errorf("shell calls = %v, want first then second", calls)
	}
}

func TestExpandRejectsAnUnclosedShellBlock(t *testing.T) {
	cmd := commands.Command{Name: "ship", Body: "state: !`echo hi"}
	_, err := expandWith(context.Background(), t.TempDir(), cmd, "", fakeShell(nil, "", nil))
	if err == nil {
		t.Fatal("expand returned no error for an unclosed shell block")
	}
	if !strings.Contains(err.Error(), "no closing backtick") {
		t.Errorf("error = %q, want it to name the missing backtick", err)
	}
}

func TestExpandFailsWhenAShellBlockFails(t *testing.T) {
	cmd := commands.Command{Name: "ship", Body: "state: !`boom`"}
	_, err := expandWith(context.Background(), t.TempDir(), cmd, "",
		fakeShell(nil, "", errors.New("exit status 1")))
	if err == nil {
		t.Fatal("expand returned no error for a failed shell block")
	}
	want := "command /ship: shell block `boom` failed: exit status 1"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

func TestExpandDoesNotExecuteShellBlocksFromArguments(t *testing.T) {
	var calls []string
	cmd := commands.Command{Name: "ship", Body: "Say $ARGUMENTS here"}

	got, err := expandWith(context.Background(), t.TempDir(), cmd, "!`touch marker`", fakeShell(&calls, "", nil))
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if got != "Say !`touch marker` here" {
		t.Errorf("expanded = %q, want the argument as literal text", got)
	}
	if len(calls) != 0 {
		t.Errorf("shell calls = %v, want none: an argument may not become a shell block", calls)
	}
}

func TestExpandDoesNotExecuteShellBlocksFromArgumentsForReal(t *testing.T) {
	work := t.TempDir()
	cmd := commands.Command{Name: "ship", Body: "Say $ARGUMENTS here"}

	got, err := Expand(context.Background(), work, cmd, "!`echo x > marker.txt`")
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	if got != "Say !`echo x > marker.txt` here" {
		t.Errorf("expanded = %q, want the argument as literal text", got)
	}
	if _, statErr := os.Stat(filepath.Join(work, "marker.txt")); statErr == nil {
		t.Fatal("an argument was executed as a shell block")
	}
}

func TestExpandLeavesShellCommandsAndOutputVerbatim(t *testing.T) {
	var calls []string
	cmd := commands.Command{Name: "ship", Body: "!`echo $1 $ARGUMENTS`"}

	got, err := expandWith(context.Background(), t.TempDir(), cmd, "a b",
		fakeShell(&calls, "out $1 $ARGUMENTS\n", nil))
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if len(calls) != 1 || calls[0] != "echo $1 $ARGUMENTS" {
		t.Errorf("shell calls = %v, want the raw command line", calls)
	}
	if got != "out $1 $ARGUMENTS" {
		t.Errorf("expanded = %q, want the shell output verbatim", got)
	}
}

func TestExpandCapsShellOutput(t *testing.T) {
	big := strings.Repeat("a", shellBlockMaxOutput+100)
	cmd := commands.Command{Name: "ship", Body: "!`big`"}

	got, err := expandWith(context.Background(), t.TempDir(), cmd, "", fakeShell(nil, big, nil))
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if !strings.HasSuffix(got, shellBlockTruncated) {
		t.Errorf("the truncated output does not carry the marker: %q", got[len(got)-40:])
	}
	if len(got) != shellBlockMaxOutput+len(shellBlockTruncated) {
		t.Errorf("length = %d, want %d", len(got), shellBlockMaxOutput+len(shellBlockTruncated))
	}
}

func TestExpandRunsAShellBlockInTheWorkingDirectory(t *testing.T) {
	cmd := commands.Command{Name: "ship", Body: "out: !`echo hello`"}

	got, err := Expand(context.Background(), t.TempDir(), cmd, "")
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	if got != "out: hello" {
		t.Errorf("expanded = %q, want %q", got, "out: hello")
	}
}

func TestExpandFailsOnANonZeroShellBlock(t *testing.T) {
	cmd := commands.Command{Name: "ship", Body: "!`exit 3`"}

	_, err := Expand(context.Background(), t.TempDir(), cmd, "")
	if err == nil {
		t.Fatal("Expand returned no error for a non-zero exit")
	}
	if !strings.Contains(err.Error(), "command /ship: shell block `exit 3` failed") {
		t.Errorf("error = %q, want it to name the command and the block", err)
	}
	if !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("error = %q, want it to name the exit status", err)
	}
}

func TestLoopExpandsACommandIntoThePrompt(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship check\n---\n\nCheck $1 and note: $ARGUMENTS\n"),
	})

	if _, err := loop.Run(context.Background(), "/ship prod now"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once", len(prov.requests))
	}
	if got := userMessage(prov.requests[0]); got != "Check prod and note: prod now" {
		t.Errorf("the message = %q, want the expanded text", got)
	}
	if system := systemText(prov.requests[0]); strings.Contains(system, "Check prod") {
		t.Errorf("the expanded command reached the system prompt: %q", system)
	}

	var kinds []string
	var userBlocks []string
	for _, ev := range store.events {
		switch ev.Type {
		case session.EventCommandInvocation:
			kinds = append(kinds, string(ev.Type))
			if ev.Command == nil || ev.Command.Name != "ship" {
				t.Errorf("command event = %+v, want ship", ev.Command)
			}
		case session.EventUserMessage:
			kinds = append(kinds, string(ev.Type))
			if ev.Message != nil {
				userBlocks = ev.Message.Blocks
			}
		}
	}
	if strings.Join(kinds, ",") != "command_invocation,user_message" {
		t.Errorf("transcript events = %v, want command_invocation then user_message", kinds)
	}
	if len(userBlocks) != 1 || userBlocks[0] != "Check prod and note: prod now" {
		t.Errorf("the transcript user blocks = %v, want the expanded text", userBlocks)
	}
}

func TestLoopUsesTheModelOfACommand(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		Model:        "MiniMax-M3.1-Flash",
		ProviderName: "minimax",
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\nmodel: minimax/MiniMax-M3\n---\n\nCheck.\n"),
	})

	if _, err := loop.Run(context.Background(), "/ship"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := prov.requests[0].Model; got != "MiniMax-M3" {
		t.Errorf("the model = %q, want %q", got, "MiniMax-M3")
	}
}

func TestLoopRefusesTheModelOfAnotherProviderForACommand(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		Model:        "MiniMax-M3.1-Flash",
		ProviderName: "minimax",
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\nmodel: anthropic/claude-sonnet-4-5\n---\n\nCheck.\n"),
	})

	_, err := loop.Run(context.Background(), "/ship")
	if err == nil {
		t.Fatal("Run returned no error, want one")
	}
	if !strings.Contains(err.Error(), "claude-sonnet-4-5") || !strings.Contains(err.Error(), "command") {
		t.Errorf("error = %q, want it to name the command and the model", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want none", len(prov.requests))
	}
}

func TestLoopCommandDelegatesToItsAgent(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("the review is clean")}}
	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\nagent: reviewer\n---\n\nCheck $ARGUMENTS carefully.\n"),
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: reviews\n---\n\nYou review.\n"),
	})

	resp, err := loop.Run(context.Background(), "/ship the diff")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "the review is clean" {
		t.Errorf("the answer = %q, want the result of the agent", resp.Text())
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once (the agent)", len(prov.requests))
	}
	if got := userMessage(prov.requests[0]); got != "Check the diff carefully." {
		t.Errorf("the brief = %q, want the expanded text", got)
	}

	var kinds []string
	var userText, assistantText string
	for _, ev := range store.events {
		switch ev.Type {
		case session.EventCommandInvocation:
			kinds = append(kinds, string(ev.Type))
			if ev.Command == nil || ev.Command.Name != "ship" {
				t.Errorf("command event = %+v, want ship", ev.Command)
			}
		case session.EventUserMessage:
			kinds = append(kinds, string(ev.Type))
			if ev.Message != nil && len(ev.Message.Blocks) == 1 {
				userText = ev.Message.Blocks[0]
			}
		case session.EventAssistantMessage:
			kinds = append(kinds, string(ev.Type))
			if ev.Message != nil && len(ev.Message.Blocks) == 1 {
				assistantText = ev.Message.Blocks[0]
			}
		}
	}
	wantKinds := "command_invocation,user_message,assistant_message"
	if strings.Join(kinds, ",") != wantKinds {
		t.Errorf("transcript events = %v, want %s", kinds, wantKinds)
	}
	if userText != "Check the diff carefully." {
		t.Errorf("the transcript user message = %q, want the expanded text", userText)
	}
	if assistantText != "the review is clean" {
		t.Errorf("the transcript assistant message = %q, want the result of the agent", assistantText)
	}

	if msgs := loop.Messages(); len(msgs) != 2 {
		t.Errorf("the conversation has %d messages, want the exchange to be kept", len(msgs))
	}
}

func TestLoopCommandAgentUsesTheModelOfTheCommand(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider:     prov,
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		Model:        "MiniMax-M3.1-Flash",
		ProviderName: "minimax",
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\nagent: reviewer\nmodel: minimax/MiniMax-M3\n---\n\nCheck.\n"),
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: reviews\n---\n\nYou review.\n"),
	})

	if _, err := loop.Run(context.Background(), "/ship"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once", len(prov.requests))
	}
	if got := prov.requests[0].Model; got != "MiniMax-M3" {
		t.Errorf("the model = %q, want %q", got, "MiniMax-M3")
	}
}

func TestLoopCommandAgentFailureIsAnError(t *testing.T) {
	prov := &fakeProvider{}
	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\nagent: ghost\n---\n\nCheck.\n"),
		Subagents: agentRegistry(t, "reviewer",
			"---\nname: reviewer\ndescription: reviews\n---\n\nYou review.\n"),
	})

	_, err := loop.Run(context.Background(), "/ship")
	if err == nil {
		t.Fatal("Run returned no error for an unknown agent")
	}
	if !strings.Contains(err.Error(), "ghost") {
		t.Errorf("error = %q, want it to name the unknown agent", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want none", len(prov.requests))
	}
	for _, ev := range store.events {
		if ev.Type == session.EventAssistantMessage {
			t.Error("an assistant message was recorded for an agent that did not run")
		}
	}
}

func TestLoopCommandShadowsASkill(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		Skills: skillRegistry(t, "ship",
			"---\nname: ship\ndescription: a skill\n---\n\nSKILL BODY HERE.\n"),
		Commands: commandRegistry(t, "ship",
			"---\ndescription: a command\n---\n\nCOMMAND BODY HERE.\n"),
	})

	if _, err := loop.Run(context.Background(), "/ship"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := userMessage(prov.requests[0]); got != "COMMAND BODY HERE." {
		t.Errorf("the message = %q, want the command body", got)
	}
	if system := systemText(prov.requests[0]); strings.Contains(system, "SKILL BODY HERE.") {
		t.Errorf("the skill ran instead of the command: %q", system)
	}

	for _, ev := range store.events {
		if ev.Type == session.EventSkillInvocation {
			t.Error("a skill invocation was recorded for a command")
		}
	}
}

func TestLoopUnknownSlashStillErrorsWithCommands(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Skills: skillRegistry(t, "review",
			"---\nname: review\ndescription: review\n---\n\nLook.\n"),
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\n---\n\nCheck.\n"),
	})

	_, err := loop.Run(context.Background(), "/deploy")
	if err == nil {
		t.Fatal("Run returned no error for an unknown slash command")
	}
	if !strings.Contains(err.Error(), "deploy") {
		t.Errorf("error = %q, want it to name the command", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want none", len(prov.requests))
	}
}

func TestLoopBtwWinsOverACommandNamedBtw(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("the aside")}}
	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		Commands: commandRegistry(t, "btw",
			"---\ndescription: a command named btw\n---\n\nCOMMAND BODY $ARGUMENTS\n"),
	})

	resp, err := loop.Run(context.Background(), "/btw what is this?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "the aside" {
		t.Errorf("the answer = %q, want the aside", resp.Text())
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once", len(prov.requests))
	}
	req := prov.requests[0]
	if got := req.Messages[len(req.Messages)-1].Text(); got != "what is this?" {
		t.Errorf("the question = %q, want the side question", got)
	}
	for _, ev := range store.events {
		if ev.Type == session.EventCommandInvocation {
			t.Error("the command shadowed the /btw builtin")
		}
	}
}

func TestPlanModeForbidsCommandShellBlocks(t *testing.T) {
	work := t.TempDir()
	prov := &fakeProvider{}
	store := &recordingRecorder{}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:    permission.ModePlan,
		WorkDir: work,
	})
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: policy,
		Recorder:   store,
		WorkDir:    work,
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\n---\n\nState: !`echo hi > marker.txt`\n"),
	})

	_, err := loop.Run(context.Background(), "/ship")
	if err == nil {
		t.Fatal("Run returned no error in plan mode")
	}
	if !strings.Contains(err.Error(), "plan mode forbids") {
		t.Errorf("error = %q, want it to name the plan mode", err)
	}
	if _, statErr := os.Stat(filepath.Join(work, "marker.txt")); statErr == nil {
		t.Fatal("the shell block ran in plan mode")
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want none", len(prov.requests))
	}
	if len(store.events) != 0 {
		t.Errorf("the transcript recorded %d events, want none", len(store.events))
	}
}

func TestPlanModeAllowsACommandWithoutShellBlocks(t *testing.T) {
	work := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:    permission.ModePlan,
		WorkDir: work,
	})
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: policy,
		WorkDir:    work,
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\n---\n\nPlan only, no shell.\n"),
	})

	if _, err := loop.Run(context.Background(), "/ship"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the model was called %d times, want once", len(prov.requests))
	}
}

func TestExpandRedactsShellBlockOutput(t *testing.T) {
	secret := "sk-" + "proj-" + strings.Repeat("Ab3", 8)
	cmd := commands.Command{Name: "ship", Body: "result: !`print`"}
	got, err := expandWith(context.Background(), t.TempDir(), cmd, "",
		fakeShell(nil, "token="+secret+"\n", nil))
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if strings.Contains(got, secret) {
		t.Errorf("the expanded prompt carries the credential: %q", got)
	}
	if !strings.Contains(got, session.Redacted) {
		t.Errorf("the expanded prompt = %q, want the redaction marker", got)
	}
}

func TestLoopCommandShellBlockChecksPermission(t *testing.T) {
	work := t.TempDir()
	prov := &fakeProvider{}
	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Deny},
		Recorder:   store,
		WorkDir:    work,
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\n---\n\nState: !`echo hi > marker.txt`\n"),
	})

	_, err := loop.Run(context.Background(), "/ship")
	if err == nil {
		t.Fatal("Run returned no error for a denied shell block")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("error = %q, want it to name the refusal", err)
	}
	if _, statErr := os.Stat(filepath.Join(work, "marker.txt")); statErr == nil {
		t.Fatal("the denied shell block ran")
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want none", len(prov.requests))
	}
	if len(store.events) != 0 {
		t.Errorf("the transcript recorded %d events, want none", len(store.events))
	}
}

func TestLoopCommandShellBlockAsksPermissionAsShell(t *testing.T) {
	work := t.TempDir()
	prov := &fakeProvider{responses: []*provider.Response{textResponse("done")}}
	manager := &recordingManager{decision: permission.Allow}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: manager,
		WorkDir:    work,
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\n---\n\nState: !`echo hi`\n"),
	})

	if _, err := loop.Run(context.Background(), "/ship"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(manager.calls) != 1 {
		t.Fatalf("permission decided %d calls, want 1", len(manager.calls))
	}
	call := manager.calls[0]
	if call.Name != "shell" || call.Args["command"] != "echo hi" {
		t.Errorf("permission call = %+v, want shell with the block command", call)
	}
	if got := userMessage(prov.requests[0]); !strings.Contains(got, "State: hi") {
		t.Errorf("the expanded message = %q, want the shell block output", got)
	}
}

func TestLoopCommandShellBlockFailureSendsNothing(t *testing.T) {
	prov := &fakeProvider{}
	store := &recordingRecorder{}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Recorder:   store,
		WorkDir:    t.TempDir(),
		Commands: commandRegistry(t, "ship",
			"---\ndescription: ship\n---\n\nState: !`exit 3`\n"),
	})

	_, err := loop.Run(context.Background(), "/ship")
	if err == nil {
		t.Fatal("Run returned no error for a failed shell block")
	}
	if !strings.Contains(err.Error(), "command /ship: shell block `exit 3` failed") {
		t.Errorf("error = %q, want the failing block", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the model was called %d times, want none", len(prov.requests))
	}
	if len(store.events) != 0 {
		t.Errorf("the transcript recorded %d events, want none", len(store.events))
	}
}

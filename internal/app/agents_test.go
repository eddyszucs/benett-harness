package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// agentTestRegistry writes one subagent definition into a throwaway
// directory and returns the registry that holds it.
func agentTestRegistry(t *testing.T, name, content string) *subagent.Registry {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := subagent.Load(dir, filepath.Join(dir, "no-user-agents"), nil)
	if err != nil {
		t.Fatalf("subagent.Load: %v", err)
	}
	return reg
}

// agentTestSession builds a session with subagents wired into its loop.
func agentTestSession(t *testing.T, prov provider.Provider, agents *subagent.Registry) *Session {
	t.Helper()

	loop := agent.New(agent.Options{
		Provider: prov,
		Tools:    tools.NewRegistry(),
		Permission: permission.NewPolicy(permission.PolicyOptions{Tables: rosterTables,
			Mode:    permission.ModeBypass,
			WorkDir: t.TempDir(),
		}),
		Subagents: agents,
		Model:     "stub/model",
	})
	return &Session{Loop: loop, SessionID: "20260101-120000-abc"}
}

// blockingAgentProvider blocks every call until its context is canceled.
type blockingAgentProvider struct {
	started chan struct{}
}

func (p *blockingAgentProvider) Name() string { return "blocking" }

func (p *blockingAgentProvider) ContextWindow(string) int { return 1000 }

func (p *blockingAgentProvider) Complete(ctx context.Context, _ provider.Request) (*provider.Response, error) {
	select {
	case p.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRunPrintAgentDelegatesToTheSubagent(t *testing.T) {
	prov := &stubProvider{response: &provider.Response{
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer of the reviewer"}},
	}}
	agents := agentTestRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n")
	sess := agentTestSession(t, prov, agents)

	var out, errOut bytes.Buffer
	if err := runPrint(context.Background(), &out, &errOut, sess, "review the code", "reviewer"); err != nil {
		t.Fatalf("runPrint: %v", err)
	}

	if !strings.Contains(out.String(), "the answer of the reviewer") {
		t.Errorf("stdout = %q, want the result of the subagent", out.String())
	}
	if !strings.Contains(errOut.String(), "session 20260101-120000-abc") {
		t.Errorf("stderr = %q, want the session id", errOut.String())
	}

	// The brief is recorded as the user message of the session, so a
	// resumed session keeps the request that was delegated.
	messages := sess.Loop.Messages()
	if len(messages) != 1 {
		t.Fatalf("the conversation holds %d messages, want the brief only", len(messages))
	}
	if messages[0].Role != provider.RoleUser || messages[0].Text() != "review the code" {
		t.Errorf("the first message = %+v, want the brief as a user message", messages[0])
	}

	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want 1 (the child call)", len(prov.requests))
	}
	req := prov.requests[0]
	system := ""
	for _, block := range req.SystemBlocks {
		system += block.Text
	}
	if !strings.Contains(system, "You review code.") {
		t.Errorf("the system prompt = %q, want the definition of the subagent", system)
	}
	found := false
	for _, message := range req.Messages {
		if message.Text() == "review the code" {
			found = true
		}
	}
	if !found {
		t.Errorf("the child request does not carry the brief: %+v", req.Messages)
	}
}

func TestRunPrintJSONAgentEmitsTheSubagentEventsAndResult(t *testing.T) {
	prov := &stubProvider{response: &provider.Response{
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer of the reviewer"}},
		Usage:   provider.Usage{InputTokens: 3, OutputTokens: 2},
	}}
	agents := agentTestRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n")
	sess := agentTestSession(t, prov, agents)

	var out, errOut bytes.Buffer
	if err := runPrintJSON(context.Background(), &out, &errOut, sess, "review the code", "reviewer", false); err != nil {
		t.Fatalf("runPrintJSON: %v", err)
	}

	for _, want := range []string{
		`"type":"session"`,
		`"type":"subagent_started"`,
		`"type":"subagent_finished"`,
		`"type":"text"`,
		"the answer of the reviewer",
		`"type":"run_finished"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout = %q, want it to contain %q", out.String(), want)
		}
	}
	if !strings.Contains(errOut.String(), "session 20260101-120000-abc") {
		t.Errorf("stderr = %q, want the session id", errOut.String())
	}
}

func TestRunPrintAgentUnknownAgentFailsBeforeTheProvider(t *testing.T) {
	prov := &stubProvider{response: &provider.Response{
		Content: []provider.Content{{Type: provider.BlockText, Text: "never"}},
	}}
	agents := agentTestRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n")
	sess := agentTestSession(t, prov, agents)

	var out, errOut bytes.Buffer
	err := runPrint(context.Background(), &out, &errOut, sess, "review the code", "ghost")
	if err == nil {
		t.Fatal("runPrint returned no error for an unknown agent")
	}
	if !strings.Contains(err.Error(), "ghost") || !strings.Contains(err.Error(), "reviewer") {
		t.Errorf("the error = %q, want it to name the agent and the available ones", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the provider was called %d times, want none", len(prov.requests))
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want it empty", out.String())
	}
	if len(sess.Loop.Messages()) != 0 {
		t.Errorf("the conversation = %+v, want it untouched by a refused delegation", sess.Loop.Messages())
	}
}

func TestSessionCloseCancelsRunningBackgroundAgents(t *testing.T) {
	prov := &blockingAgentProvider{started: make(chan struct{}, 4)}
	agents := agentTestRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n")
	sess := agentTestSession(t, prov, agents)

	handle, err := sess.Loop.SpawnAgent(context.Background(), "reviewer", "review the code")
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	select {
	case <-prov.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the child never reached the provider")
	}

	if err := sess.Close("test"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, waitErr := sess.Loop.WaitAgent(context.Background(), handle)
		done <- waitErr
	}()
	select {
	case waitErr := <-done:
		if waitErr == nil {
			t.Fatal("the child finished without an error after the session closed")
		}
		if !errors.Is(waitErr, context.Canceled) {
			t.Errorf("the error = %v, want it to wrap context.Canceled", waitErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the child was not canceled when the session closed")
	}
}

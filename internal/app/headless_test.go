package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// stubContextWindow is the size of the context the stub provider declares.
const stubContextWindow = 4321

// stubProvider answers with a fixed response.
//
// The provider is a stub because the test is about the harness: the model is
// the only piece that is not here, and the test reaches no network.
type stubProvider struct {
	response *provider.Response
	err      error
	requests []provider.Request
}

func (p *stubProvider) Name() string { return "stub" }

func (p *stubProvider) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if p.err != nil {
		return nil, p.err
	}
	return p.response, nil
}

func (p *stubProvider) ContextWindow(string) int { return stubContextWindow }

// streamingProvider answers with a response but never streams its text.
//
// A provider that produces nothing printable is the case the headless mode
// has to handle: the answer is printed at the end instead of as it arrives.
type streamingProvider struct {
	stubProvider
}

func (p *streamingProvider) Stream(_ context.Context, req provider.Request, _ provider.EventSink) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if p.err != nil {
		return nil, p.err
	}
	return p.response, nil
}

// stubSession returns a session that runs on the provider given.
func stubSession(t *testing.T, prov provider.Provider, id string) *Session {
	t.Helper()

	loop := agent.New(agent.Options{
		Provider: prov,
		Tools:    tools.NewRegistry(),
		Permission: permission.NewPolicy(permission.PolicyOptions{Tables: rosterTables,
			Mode:    permission.ModeBypass,
			WorkDir: t.TempDir(),
		}),
		Model: "stub/model",
	})

	return &Session{Loop: loop, SessionID: id}
}

// restoreWorkDir gives the working directory of the process back when the
// test is done.
//
// The session moves the process into the directory it runs in, and the
// directory of the process is global state.
func restoreWorkDir(t *testing.T) {
	t.Helper()

	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("the working directory of the process: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Errorf("restore the working directory of the process: %v", err)
		}
	})
}

// TestRunPrintWritesTheAnswerToStdout checks the headless mode.
//
// stdout carries the answer of the model and nothing else, so a script that
// reads it does not have to strip a header off it.
func TestRunPrintWritesTheAnswerToStdout(t *testing.T) {
	prov := &stubProvider{response: &provider.Response{
		Model:   "stub-model",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer"}},
	}}

	var out, errOut bytes.Buffer
	sess := stubSession(t, prov, "20260101-120000-abc")

	if err := runPrint(context.Background(), &out, &errOut, sess, "the task", ""); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	if got := out.String(); got != "the answer" {
		t.Errorf("the answer is %q, want %q", got, "the answer")
	}
	if got := errOut.String(); got != "session 20260101-120000-abc\n" {
		t.Errorf("the log is %q, want the identifier of the session", got)
	}
}

// TestRunPrintPrintsTheAnswerOfAProviderThatStreamsNothing checks the answer
// of a provider that produced nothing printable.
//
// The sink already streamed the text as it arrived; only a provider that
// printed nothing needs the final answer here.
func TestRunPrintPrintsTheAnswerOfAProviderThatStreamsNothing(t *testing.T) {
	prov := &streamingProvider{stubProvider{response: &provider.Response{
		Model:   "stub-model",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the answer"}},
	}}}

	var out, errOut bytes.Buffer
	sess := stubSession(t, prov, "20260101-120000-abc")

	if err := runPrint(context.Background(), &out, &errOut, sess, "the task", ""); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	if got := out.String(); got != "the answer\n" {
		t.Errorf("the answer is %q, want %q", got, "the answer\n")
	}
}

// TestRunPrintReportsTheFailureOfTheModel checks that the failure of the
// model reaches the caller.
func TestRunPrintReportsTheFailureOfTheModel(t *testing.T) {
	prov := &stubProvider{err: fmt.Errorf("the model is down")}

	var out, errOut bytes.Buffer
	sess := stubSession(t, prov, "20260101-120000-abc")

	err := runPrint(context.Background(), &out, &errOut, sess, "the task", "")
	if err == nil {
		t.Fatal("the run returned no error")
	}
	if !strings.Contains(err.Error(), "the model is down") {
		t.Errorf("the error %q does not carry the failure of the model", err)
	}
	if got := out.String(); got != "" {
		t.Errorf("the answer is %q, want nothing", got)
	}
	if !strings.Contains(errOut.String(), "session 20260101-120000-abc") {
		t.Errorf("the log does not name the session: %q", errOut.String())
	}
}

// TestPrintSinkWritesTheEvents checks what the headless log holds.
//
// The log of a headless run says what the harness did and why: a remark of
// the session, the result of a tool and the life of a subagent are all part
// of it.
func TestPrintSinkWritesTheEvents(t *testing.T) {
	cases := []struct {
		name  string
		write func(*printSink)
		want  string
	}{
		{
			name:  "the text of the model",
			write: func(s *printSink) { s.TextDelta("the text") },
			want:  "the text",
		},
		{
			name:  "the result of a tool",
			write: func(s *printSink) { s.ToolResult("id", "write_file", "wrote 3 bytes", false) },
			want:  "[write_file] wrote 3 bytes",
		},
		{
			name:  "the failure of a tool",
			write: func(s *printSink) { s.ToolResult("id", "write_file", "permission denied", true) },
			want:  "[write_file failed] permission denied",
		},
		{
			name:  "a remark of the session",
			write: func(s *printSink) { s.Notice("the server did not come up") },
			want:  "[benett] the server did not come up",
		},
		{
			name:  "a subagent that starts",
			write: func(s *printSink) { s.SubagentStarted("reviewer") },
			want:  "[subagent reviewer] running",
		},
		{
			name:  "the activity of a subagent",
			write: func(s *printSink) { s.SubagentActivity("reviewer", "read a file") },
			want:  "[subagent reviewer] read a file",
		},
		{
			name:  "a subagent that finishes",
			write: func(s *printSink) { s.SubagentFinished("reviewer", provider.Usage{InputTokens: 10, OutputTokens: 5}) },
			want:  "[subagent reviewer] finished: 10 tokens in, 5 tokens out",
		},
		{
			name:  "a subagent that fails",
			write: func(s *printSink) { s.SubagentFailed("reviewer", fmt.Errorf("it died")) },
			want:  "[subagent reviewer] failed: it died",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := &printSink{out: &out}

			tc.write(sink)

			if got := out.String(); !strings.Contains(got, tc.want) {
				t.Errorf("the log is %q, want it to hold %q", got, tc.want)
			}
		})
	}
}

// TestPrintSinkWritesNothingForTheEventsOfACall checks the events the
// headless log does not carry.
//
// The log of a headless run is a log of what happened, not a replay of the
// stream of the model.
func TestPrintSinkWritesNothingForTheEventsOfACall(t *testing.T) {
	cases := []struct {
		name  string
		write func(*printSink)
	}{
		{name: "the start of a tool call", write: func(s *printSink) { s.ToolCallStarted("id", "write_file") }},
		{name: "the arguments of a tool call", write: func(s *printSink) { s.ToolCallDelta("id", "{") }},
		{name: "the end of a tool call", write: func(s *printSink) { s.ToolCallCompleted("id", "write_file", nil) }},
		{name: "the accounting of the tokens", write: func(s *printSink) { s.TokenUsage(provider.Usage{InputTokens: 10}) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := &printSink{out: &out}

			tc.write(sink)

			if got := out.String(); got != "" {
				t.Errorf("the log is %q, want nothing", got)
			}
		})
	}
}

// TestRunWritesTheAnswerOfTheModelToStdout checks the headless run from
// the top: the configuration, the provider, the session and the answer.
//
// The provider of the test is a server of the test: it answers in the format
// of the Anthropic API, and the run reaches no network.
func TestRunWritesTheAnswerOfTheModelToStdout(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"message_start","message":{"model":"stub-model","usage":{"input_tokens":11}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"the answer"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer server.Close()

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"MINIMAX_API_KEY"}}}`,
		server.URL))
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	var out, errOut bytes.Buffer
	if err := Run(&out, &errOut, Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		TrustedProject: true,
		Print:          "the task",
	}); err != nil {
		t.Fatalf("the run failed: %v", err)
	}

	// The answer of the model reaches stdout. The remarks of the session
	// do not: stdout carries the answer and nothing else, so a remark
	// goes to the error output.
	if !strings.HasSuffix(out.String(), "the answer") {
		t.Errorf("the output does not end with the answer of the model: %q", out.String())
	}
	if strings.Contains(out.String(), "the web search of the provider is off for this session") {
		t.Errorf("the output holds a remark of the session: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "the web search of the provider is off for this session") {
		t.Errorf("the log does not hold the remark of the session: %q", errOut.String())
	}
	if !strings.HasPrefix(errOut.String(), "session ") {
		t.Errorf("the log does not name the session: %q", errOut.String())
	}
}

// TestRunReportsTheMCPServerThatDidNotComeUp checks the warning of a
// server that did not come up.
//
// A tool the model may ask for and that is not there is a tool the user has
// to know about, and the warning is printed as it happens.
func TestRunReportsTheMCPServerThatDidNotComeUp(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	// The provider cannot be reached: the run fails at the first request.
	// The failure is not what this test is about, but the run has to reach
	// the request for the server to be started.
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"),
		`{"providers":{"stub":{"api_type":"anthropic","base_url":"://unreachable",`+
			`"api_key_env":"MINIMAX_API_KEY"}}}`)
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	// A server whose command does not exist: it cannot come up.
	projectDir := filepath.Join(work, ".benett")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("create the project directory: %v", err)
	}
	servers := `{"mcpServers":{"broken":{"command":"benett-no-such-command"}}}`
	if err := os.WriteFile(filepath.Join(projectDir, ".mcp.json"), []byte(servers), 0o644); err != nil {
		t.Fatalf("write the MCP servers: %v", err)
	}

	var out, errOut bytes.Buffer
	err := Run(&out, &errOut, Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		TrustedProject: true,
		Print:          "the task",
	})
	if err == nil {
		t.Fatal("the run returned no error although the provider cannot be reached")
	}
	if !strings.Contains(err.Error(), "unreachable") {
		t.Errorf("the error %q does not name the provider that could not be reached", err)
	}
	if !strings.Contains(errOut.String(), `the MCP server "broken"`) {
		t.Errorf("the log does not report the server that did not come up: %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), "benett: ") {
		t.Errorf("the log does not carry the prefix of the harness: %q", errOut.String())
	}
}

// TestRunReportsTheMCPServersThatCannotBeRead checks the warning of a
// configuration of servers that cannot be read.
//
// A server that did not load is a server the model cannot call.
func TestRunReportsTheMCPServersThatCannotBeRead(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"),
		`{"providers":{"stub":{"api_type":"anthropic","base_url":"://unreachable","api_key_env":"MINIMAX_API_KEY"}}}`)
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	projectDir := filepath.Join(work, ".benett")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("create the project directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".mcp.json"), []byte(`{"mcpServers":`), 0o644); err != nil {
		t.Fatalf("write the MCP servers: %v", err)
	}

	var out, errOut bytes.Buffer
	_ = Run(&out, &errOut, Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		TrustedProject: true,
		Print:          "the task",
	})

	if !strings.Contains(errOut.String(), "benett: parse the MCP servers") {
		t.Errorf("the log does not report the servers that could not be read: %q", errOut.String())
	}
}

// TestRunReportsASkillThatDidNotLoad checks the warning of a skill that
// cannot be used.
//
// A skill that did not load is a skill the user believes in and cannot use.
func TestRunReportsASkillThatDidNotLoad(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"),
		`{"providers":{"stub":{"api_type":"anthropic","base_url":"://unreachable","api_key_env":"MINIMAX_API_KEY"}}}`)
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	skillDir := filepath.Join(work, ".benett", "skills", "broken")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("create the skill directory: %v", err)
	}
	// A skill without a name and without a description is not a skill:
	// there is nothing to invoke it by.
	skill := "---\nuser-invocable: true\n---\n\nthe body of a skill\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatalf("write the skill: %v", err)
	}

	var out, errOut bytes.Buffer
	_ = Run(&out, &errOut, Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		TrustedProject: true,
		Print:          "the task",
	})

	if !strings.Contains(errOut.String(), "benett: skill") {
		t.Errorf("the log does not report the skill that did not load: %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), "no name and no description") {
		t.Errorf("the log does not say why the skill did not load: %q", errOut.String())
	}
}

// TestRunRemovesTheOldTranscripts checks that the memory of the old sessions
// is not deleted quietly.
//
// Deleting the memory of a session is not something that happens without a
// word.
func TestRunRemovesTheOldTranscripts(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	// The session keeps one transcript, and the run opens another one.
	// The provider cannot be reached, so the run stops at the first
	// request: the pruning happens before it.
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"),
		`{"providers":{"stub":{"api_type":"anthropic","base_url":"://unreachable","api_key_env":"MINIMAX_API_KEY"}}}`)
	writeProjectConfig(t, work, `{"sessions":{"max_count":1},"model":"stub/model"}`)

	store := session.NewStore(filepath.Join(home, config.DirName, "sessions"))
	for i := 0; i < 2; i++ {
		writer, id, err := store.CreateNew(session.SessionInfo{Model: "stub/model"})
		if err != nil {
			t.Fatalf("CreateNew: %v", err)
		}
		if err := writer.Close("completed"); err != nil {
			t.Fatalf("Close: %v", err)
		}

		// The transcripts of the old sessions are older than the one the
		// run opens, so the order of the pruning does not depend on the
		// clock of the machine.
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(store.Path(id), old, old); err != nil {
			t.Fatalf("Chtimes: %v", err)
		}
	}

	var out, errOut bytes.Buffer
	err := Run(&out, &errOut, Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		TrustedProject: true,
		Print:          "the task",
	})
	if err == nil {
		t.Fatal("the run returned no error although the provider cannot be reached")
	}
	if !strings.Contains(errOut.String(), "removed 2 old session transcripts") {
		t.Errorf("the log does not say that the old transcripts were removed: %q", errOut.String())
	}
}

package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// The environment that turns the test binary into a server.
const (
	envHelper   = "BENETT_MCP_HELPER"
	envHelperIn = "BENETT_MCP_HELPER_INPUT"
)

// TestHelperServer is the MCP server of the tests.
//
// The test binary re-executes itself with the environment that tells it to
// be a server. The server speaks the protocol on its standard input and
// output, so the transport is tested against a real process and not
// against a mock.
func TestHelperServer(t *testing.T) {
	era := os.Getenv(envHelper)
	if era == "" {
		t.Skip("not the helper process")
	}

	switch era {
	case "broken":
		// The server writes something that is not a message and stops.
		fmt.Fprintln(os.Stdout, "this is not a message")
		fmt.Fprintln(os.Stderr, "the server is broken")
		os.Exit(1)
	case "legacy":
		serveLegacy()
	case "notify":
		serveNotify()
	case "changing":
		serveChanging()
	case "cwd":
		// The server reports its working directory as a log line, which
		// is where the transport keeps what is not a message.
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, wd)
	default:
		serveModern()
	}

	os.Exit(0)
}

// serveModern answers like a server of the modern era.
func serveModern() {
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		var msg message
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}

		switch msg.Method {
		case methodDiscover:
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(discoverResult{
					ResultType:        "complete",
					SupportedVersions: []string{VersionModern},
					Capabilities:      map[string]any{"tools": map[string]any{}},
					Meta: map[string]any{
						metaServerInfo: map[string]any{"name": "helper", "version": "1.0"},
					},
				}),
			})
		case methodToolsList:
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(listResult{
					ResultType: "complete",
					Tools: []Tool{{
						Name:        "echo",
						Description: "Echoes the text it is given",
						InputSchema: map[string]any{
							"type":       "object",
							"properties": map[string]any{"text": map[string]any{"type": "string"}},
						},
					}},
				}),
			})
		case methodToolsCall:
			text := ""
			if args, ok := msg.Params["arguments"].(map[string]any); ok {
				text, _ = args["text"].(string)
			}
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(callResult{
					ResultType: "complete",
					Content:    []contentBlock{{Type: "text", Text: "echo: " + text}},
				}),
			})
		}
	}
}

// serveLegacy answers like a server of the legacy era.
func serveLegacy() {
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		var msg message
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}

		switch msg.Method {
		case methodDiscover:
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Error:   &rpcError{Code: CodeMethodNotFound, Message: "unknown method"},
			})
		case methodInitialize:
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(initializeResult{
					ProtocolVersion: VersionLegacy,
					Capabilities:    map[string]any{"tools": map[string]any{}},
					ServerInfo:      serverInfo{Name: "helper", Version: "1.0"},
				}),
			})
		case methodToolsList:
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(listResult{
					Tools: []Tool{{Name: "echo", Description: "Echoes the text it is given"}},
				}),
			})
		case methodToolsCall:
			text := ""
			if args, ok := msg.Params["arguments"].(map[string]any); ok {
				text, _ = args["text"].(string)
			}
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(callResult{
					Content: []contentBlock{{Type: "text", Text: "echo: " + text}},
				}),
			})
		}
	}
}

// serveNotify sends a notification of a tools list change before it answers
// the discovery request.
func serveNotify() {
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		var msg message
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		if msg.Method != methodDiscover {
			continue
		}

		_ = encoder.Encode(message{
			JSONRPC: "2.0",
			Method:  methodToolsListChanged,
		})
		_ = encoder.Encode(message{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Result: mustJSON(discoverResult{
				ResultType:        "complete",
				SupportedVersions: []string{VersionModern},
			}),
		})
	}
}

// serveChanging serves the tools of a modern server whose list changes after
// the tool "alpha" is called: it emits notifications/tools/list_changed and
// answers the next tools/list with beta, gamma and delta.
func serveChanging() {
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	changed := false

	for scanner.Scan() {
		var msg message
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}

		switch msg.Method {
		case methodDiscover:
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(discoverResult{
					ResultType:        "complete",
					SupportedVersions: []string{VersionModern},
					Capabilities:      map[string]any{"tools": map[string]any{}},
				}),
			})
		case methodToolsList:
			list := []Tool{{Name: "alpha"}, {Name: "beta"}}
			if changed {
				list = []Tool{{Name: "beta"}, {Name: "gamma"}, {Name: "delta"}}
			}
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(listResult{
					ResultType: "complete",
					Tools:      list,
				}),
			})
		case methodToolsCall:
			name, _ := msg.Params["name"].(string)
			_ = encoder.Encode(message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result: mustJSON(callResult{
					ResultType: "complete",
					Content:    []contentBlock{{Type: "text", Text: name + " called"}},
				}),
			})

			if name == "alpha" && !changed {
				changed = true
				_ = encoder.Encode(message{
					JSONRPC: "2.0",
					Method:  methodToolsListChanged,
				})
			}
		}
	}
}

// mustJSON encodes a value and stops when it cannot.
func mustJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

// helperServer returns the configuration of the helper server.
func helperServer(t *testing.T, era string) Server {
	t.Helper()

	return Server{
		Name:    "helper",
		Type:    "stdio",
		Command: os.Args[0],
		Args:    []string{"-test.run=TestHelperServer"},
		Env:     map[string]string{envHelper: era},
	}
}

// TestStdioTransportRunsTheServerInItsDir checks that a server with a
// working directory of its own starts in it, not in the directory the
// harness process happens to be in.
func TestStdioTransportRunsTheServerInItsDir(t *testing.T) {
	dir := t.TempDir()
	server := helperServer(t, "cwd")
	server.Dir = dir

	transport, err := newStdioTransport(server)
	if err != nil {
		t.Fatalf("newStdioTransport: %v", err)
	}
	defer transport.close()

	deadline := time.Now().Add(5 * time.Second)
	var logs []string
	for time.Now().Before(deadline) {
		logs = transport.logs()
		if len(logs) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(logs) == 0 {
		t.Fatal("the server reported no working directory")
	}
	got := strings.TrimSpace(logs[0])
	want := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		want = resolved
	}
	if resolved, err := filepath.EvalSymlinks(got); err == nil {
		got = resolved
	}
	if !strings.EqualFold(got, want) {
		t.Errorf("the working directory of the server = %q, want %q", got, want)
	}
}

func TestStdioTransportKeepsTheLogOfTheServer(t *testing.T) {
	transport, err := newStdioTransport(helperServer(t, "broken"))
	if err != nil {
		t.Fatalf("newStdioTransport: %v", err)
	}
	defer transport.close()

	// The server writes a line that is not a message and stops. The line
	// is the log of the server, and the connection is closed.
	//
	// The two lines arrive on different streams, read by different
	// goroutines, so the first line to land is not necessarily both
	// lines: poll until both are kept, not until any line is.
	deadline := time.Now().Add(5 * time.Second)
	var logs []string
	for time.Now().Before(deadline) {
		logs = transport.logs()
		joined := strings.Join(logs, "\n")
		if strings.Contains(joined, "this is not a message") && strings.Contains(joined, "the server is broken") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if len(logs) == 0 {
		t.Fatal("the log of the server is empty, want the line it wrote")
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "this is not a message") {
		t.Errorf("the log = %q, want the line of the server", joined)
	}
	if !strings.Contains(joined, "the server is broken") {
		t.Errorf("the log = %q, want the line the server wrote on its error stream", joined)
	}
}

func TestStdioTransportDispatchesAServerNotification(t *testing.T) {
	var _ notificationSource = (*stdioTransport)(nil)

	transport, err := newStdioTransport(helperServer(t, "notify"))
	if err != nil {
		t.Fatalf("newStdioTransport: %v", err)
	}
	defer transport.close()

	methods := make(chan string, 1)
	transport.setNotificationHandler(func(method string) {
		methods <- method
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := transport.request(ctx, &message{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Method:  methodDiscover,
	}); err != nil {
		t.Fatalf("request: %v", err)
	}

	select {
	case got := <-methods:
		if got != methodToolsListChanged {
			t.Errorf("the notification = %q, want %q", got, methodToolsListChanged)
		}
	case <-ctx.Done():
		t.Fatal("the handler got no notification")
	}
}

func TestServerCommandKeepsTheProgramAndItsArguments(t *testing.T) {
	t.Run("a command that is found", func(t *testing.T) {
		cmd := serverCommand(Server{Command: "go", Args: []string{"version"}})
		if cmd.Path == "" {
			t.Error("the program is empty")
		}
		if len(cmd.Args) < 2 || cmd.Args[len(cmd.Args)-1] != "version" {
			t.Errorf("the arguments = %v, want the version", cmd.Args)
		}
	})

	t.Run("a command that is not found", func(t *testing.T) {
		cmd := serverCommand(Server{Command: "no-such-command-here", Args: []string{"x"}})
		if cmd.Path == "" {
			t.Error("the program is empty")
		}
	})
}

// TestServerEnvKeepsTheAllowedVariables checks that a server sees the
// variables of the machine and the ones it declares, and nothing else.
//
// A server is a third party: it is a program the session starts, and a
// third party does not read the credential of the user.
func TestServerEnvKeepsTheAllowedVariables(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("BENNETT_MCP_TEST_UNDECLARED", "undeclared")
	t.Setenv("MINIMAX_API_KEY", "the-secret-key")

	env := envMap(serverEnv(Server{Env: map[string]string{"BENNETT_MCP_TEST_ADDED": "added"}}))

	if env["BENNETT_MCP_TEST_ADDED"] != "added" {
		t.Error("the variable of the server is missing")
	}
	if env["TERM"] != "xterm-256color" {
		t.Errorf("TERM = %q, want the value of the machine", env["TERM"])
	}
	if _, ok := env["BENNETT_MCP_TEST_UNDECLARED"]; ok {
		t.Error("the server sees a variable it did not ask for")
	}
	if _, ok := env["MINIMAX_API_KEY"]; ok {
		t.Error("the server sees the credential of the user")
	}
	if _, ok := os.LookupEnv("PATH"); ok {
		if _, ok := env["PATH"]; !ok {
			t.Error("the environment of the server has no PATH")
		}
	}
}

// TestServerEnvWithoutVariables checks that a server that declares nothing
// still gets an environment of its own.
//
// A nil environment means that the process inherits the whole environment
// of the harness, the API key included.
func TestServerEnvWithoutVariables(t *testing.T) {
	t.Setenv("MINIMAX_API_KEY", "the-secret-key")

	env := serverEnv(Server{})
	if env == nil {
		t.Fatal("the environment of the server is nil, want the variables of the machine")
	}

	values := envMap(env)
	if _, ok := values["MINIMAX_API_KEY"]; ok {
		t.Error("the server sees the credential of the user")
	}
}

// TestServerEnvDropsTheCredentials checks that the environment of a server
// carries no credential.
func TestServerEnvDropsTheCredentials(t *testing.T) {
	names := []string{
		"MINIMAX_API_KEY",
		"ANTHROPIC_API_KEY",
		"GITHUB_TOKEN",
		"MY_SECRET",
		"DB_PASSWORD",
		"DB_PASSWD",
		"APP_CREDENTIALS",
		"APP_CREDENTIAL",
		"API_KEY",
		"TOKEN",
		"SECRET",
		"PASSWORD",
		"AWS_SECRET_ACCESS_KEY",
		"AWS_SESSION_TOKEN",
	}

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "the-secret")

			env := envMap(serverEnv(Server{}))
			if value, ok := env[name]; ok {
				t.Errorf("the environment of the server carries %s=%s", name, value)
			}
		})
	}
}

// envMap turns an environment into a map.
func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		out[name] = value
	}
	return out
}

// newTestRegistry returns a registry for the tests.
func newTestRegistry() *tools.Registry {
	return tools.NewRegistry()
}

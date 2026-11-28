package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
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

func TestStdioTransportKeepsTheLogOfTheServer(t *testing.T) {
	transport, err := newStdioTransport(helperServer(t, "broken"))
	if err != nil {
		t.Fatalf("newStdioTransport: %v", err)
	}
	defer transport.close()

	// The server writes a line that is not a message and stops. The line
	// is the log of the server, and the connection is closed.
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

func TestServerEnvKeepsTheEnvironmentOfTheHarness(t *testing.T) {
	t.Setenv("BENETT_MCP_TEST_KEEP", "kept")

	env := serverEnv(Server{Env: map[string]string{"BENETT_MCP_TEST_ADDED": "added"}})

	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "BENETT_MCP_TEST_KEEP=kept") {
		t.Error("the environment of the harness is gone, want it kept")
	}
	if !strings.Contains(joined, "BENETT_MCP_TEST_ADDED=added") {
		t.Error("the variable of the server is missing")
	}
}

func TestServerEnvWithoutVariables(t *testing.T) {
	if env := serverEnv(Server{}); env != nil {
		t.Errorf("the environment = %v, want it unchanged", env)
	}
}

// newTestRegistry returns a registry for the tests.
func newTestRegistry() *tools.Registry {
	return tools.NewRegistry()
}

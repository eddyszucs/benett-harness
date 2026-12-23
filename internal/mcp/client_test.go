package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeTransport answers with scripted messages and records what it was
// asked.
//
// A method may have more than one answer: the first call gets the first
// answer, the second call the second one, and the last answer is repeated
// after that.
type fakeTransport struct {
	// answers maps a method to the answers it gives.
	answers map[string][]*message

	// requests holds the requests the client sent.
	requests []*message

	// notifications holds the notifications the client sent.
	notifications []*message

	// fail is returned instead of an answer.
	fail error

	// logLines are the lines the server wrote that were not messages.
	logLines []string

	// handler is the function called with the method of a notification
	// the fake server pushes.
	handler func(string)

	// blockTools, when non-nil, makes a tools/list request wait until the
	// channel is closed or receives a value before it is answered. Nil
	// means the request is not gated.
	blockTools chan struct{}

	// toolsListCalls counts the tools/list requests the client sent.
	toolsListCalls atomic.Int32
}

// notificationSource is implemented by the fake transport: a test fires a
// server notification through it.
var _ notificationSource = (*fakeTransport)(nil)

func (t *fakeTransport) request(ctx context.Context, req *message) (*message, error) {
	t.requests = append(t.requests, req)

	if req.Method == methodToolsList {
		t.toolsListCalls.Add(1)
		if gate := t.blockTools; gate != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-gate:
			}
		}
	}

	if t.fail != nil {
		return nil, t.fail
	}

	answers, ok := t.answers[req.Method]
	if !ok || len(answers) == 0 {
		return &message{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: CodeMethodNotFound, Message: "unknown method " + req.Method},
		}, nil
	}

	answer := answers[0]
	if len(answers) > 1 {
		t.answers[req.Method] = answers[1:]
	}

	return &message{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  answer.Result,
		Error:   answer.Error,
	}, nil
}

func (t *fakeTransport) notify(ctx context.Context, method string, params map[string]any) error {
	t.notifications = append(t.notifications, &message{JSONRPC: "2.0", Method: method, Params: params})
	return nil
}

func (t *fakeTransport) logs() []string { return t.logLines }

func (t *fakeTransport) setProtocolVersion(string) {}

func (t *fakeTransport) close() error { return nil }

func (t *fakeTransport) setNotificationHandler(fn func(method string)) {
	t.handler = fn
}

// setTools replaces the answer of tools/list.
func (t *fakeTransport) setTools(list ...Tool) {
	t.answers[methodToolsList] = []*message{result(listResult{
		ResultType: "complete",
		Tools:      list,
	})}
}

// result builds a message that carries a result.
func result(value any) *message {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return &message{Result: data}
}

// errorResult builds a message that carries a JSON-RPC error.
func errorResult(code int, text string, data any) *message {
	msg := &message{Error: &rpcError{Code: code, Message: text}}
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			panic(err)
		}
		msg.Error.Data = raw
	}
	return msg
}

// modernServer answers like a server of the modern era.
func modernServer() *fakeTransport {
	return &fakeTransport{answers: map[string][]*message{
		methodDiscover: {result(discoverResult{
			ResultType:        "complete",
			SupportedVersions: []string{VersionModern},
			Capabilities:      map[string]any{"tools": map[string]any{}},
			Meta: map[string]any{
				metaServerInfo: map[string]any{"name": "test-server", "version": "1.2.3"},
			},
		})},
		methodToolsList: {result(listResult{
			ResultType: "complete",
			Tools: []Tool{
				{Name: "echo", Description: "Echoes a text", InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
					"required":   []string{"text"},
				}},
			},
		})},
		methodToolsCall: {result(callResult{
			ResultType: "complete",
			Content:    []contentBlock{{Type: "text", Text: "echoed"}},
		})},
	}}
}

// legacyServer answers like a server of the legacy era: it does not know
// the discovery method, and it wants the handshake.
func legacyServer() *fakeTransport {
	return &fakeTransport{answers: map[string][]*message{
		methodInitialize: {result(initializeResult{
			ProtocolVersion: VersionLegacy,
			Capabilities:    map[string]any{"tools": map[string]any{}},
			ServerInfo:      serverInfo{Name: "old-server", Version: "0.1"},
		})},
		methodToolsList: {result(listResult{
			Tools: []Tool{{Name: "echo", Description: "Echoes a text"}},
		})},
		methodToolsCall: {result(callResult{
			Content: []contentBlock{{Type: "text", Text: "echoed"}},
		})},
	}}
}

func TestNewClientAgainstAModernServer(t *testing.T) {
	transport := modernServer()

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if !client.modern {
		t.Error("the client did not detect the modern era")
	}
	if client.Version() != VersionModern {
		t.Errorf("the version = %q, want %q", client.Version(), VersionModern)
	}
	if client.Info().Name != "test-server" {
		t.Errorf("the name of the server = %q, want %q", client.Info().Name, "test-server")
	}

	// The modern requests carry the version and the identity of the
	// client in their metadata.
	if len(transport.requests) == 0 {
		t.Fatal("the client sent no request")
	}
	meta, ok := transport.requests[0].Params["_meta"].(map[string]any)
	if !ok {
		t.Fatalf("the request carries no metadata: %v", transport.requests[0].Params)
	}
	if meta[metaProtocolVersion] != VersionModern {
		t.Errorf("the metadata declares the version %v, want %q", meta[metaProtocolVersion], VersionModern)
	}
	if _, ok := meta[metaClientInfo]; !ok {
		t.Error("the metadata does not declare the client")
	}
}

func TestNewClientAgainstALegacyServer(t *testing.T) {
	transport := legacyServer()

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if client.modern {
		t.Error("the client did not detect the legacy era")
	}
	if client.Version() != VersionLegacy {
		t.Errorf("the version = %q, want %q", client.Version(), VersionLegacy)
	}
	if client.Info().Name != "old-server" {
		t.Errorf("the name of the server = %q, want %q", client.Info().Name, "old-server")
	}

	// The handshake ends with the notification of the legacy era.
	if len(transport.notifications) != 1 {
		t.Fatalf("the client sent %d notifications, want one", len(transport.notifications))
	}
	if transport.notifications[0].Method != methodInitialized {
		t.Errorf("the notification = %q, want %q", transport.notifications[0].Method, methodInitialized)
	}
}

func TestNewClientRetriesWithAVersionTheServerSupports(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodDiscover: {
			errorResult(CodeUnsupportedVersion, "Unsupported protocol version",
				unsupportedVersionData{Supported: []string{"2027-01-01"}, Requested: VersionModern}),
			result(discoverResult{
				ResultType:        "complete",
				SupportedVersions: []string{"2027-01-01"},
			}),
		},
		methodToolsList: {result(listResult{Tools: []Tool{{Name: "echo"}}})},
	}}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// The client asked again with the version the server named.
	if client.Version() != "2027-01-01" {
		t.Errorf("the version = %q, want %q", client.Version(), "2027-01-01")
	}
	if !client.modern {
		t.Error("the client did not detect the modern era")
	}
}

func TestNewClientFailsWhenNoVersionIsSupported(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodDiscover: {errorResult(CodeUnsupportedVersion, "Unsupported protocol version",
			unsupportedVersionData{Supported: []string{}, Requested: VersionModern})},
	}}

	if _, err := NewClient(context.Background(), transport); err == nil {
		t.Fatal("NewClient returned no error, want one")
	}
}

func TestToolsOfAModernServer(t *testing.T) {
	transport := modernServer()

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	list, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}

	if len(list) != 1 {
		t.Fatalf("the server exposed %d tools, want one", len(list))
	}
	if list[0].Name != "echo" {
		t.Errorf("the tool = %q, want %q", list[0].Name, "echo")
	}
	if list[0].Description != "Echoes a text" {
		t.Errorf("the description = %q, want %q", list[0].Description, "Echoes a text")
	}
}

func TestToolsArePaged(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodDiscover: modernServer().answers[methodDiscover],
		methodToolsList: {
			result(listResult{Tools: []Tool{{Name: "first"}}, NextCursor: "next"}),
			result(listResult{Tools: []Tool{{Name: "second"}}}),
		},
	}}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	list, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}

	if len(list) != 2 {
		t.Fatalf("the server exposed %d tools, want two: %v", len(list), list)
	}
	if list[0].Name != "first" || list[1].Name != "second" {
		t.Errorf("the tools = %v, want the two pages", list)
	}

	// The second page was asked for with the cursor of the first one.
	var paged *message
	for _, req := range transport.requests {
		if req.Method == methodToolsList && req.Params["cursor"] == "next" {
			paged = req
		}
	}
	if paged == nil {
		t.Error("the client did not ask for the second page")
	}
}

func TestCallOfATool(t *testing.T) {
	transport := modernServer()

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	out, err := client.Call(context.Background(), "echo", map[string]any{"text": "hello"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out != "echoed" {
		t.Errorf("the result = %q, want %q", out, "echoed")
	}

	// The arguments travel as they are.
	var call *message
	for _, req := range transport.requests {
		if req.Method == methodToolsCall {
			call = req
		}
	}
	if call == nil {
		t.Fatal("the tool was not called")
	}
	if call.Params["name"] != "echo" {
		t.Errorf("the name = %v, want %q", call.Params["name"], "echo")
	}
	args, ok := call.Params["arguments"].(map[string]any)
	if !ok {
		t.Fatalf("the arguments = %v, want an object", call.Params["arguments"])
	}
	if args["text"] != "hello" {
		t.Errorf("the argument = %v, want %q", args["text"], "hello")
	}
}

func TestCallOfAToolThatFailed(t *testing.T) {
	transport := modernServer()
	transport.answers[methodToolsCall] = []*message{result(callResult{
		Content: []contentBlock{{Type: "text", Text: "the file is gone"}},
		IsError: true,
	})}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	out, err := client.Call(context.Background(), "echo", nil)
	if err == nil {
		t.Fatal("Call returned no error, want one")
	}
	if out != "" {
		t.Errorf("the result = %q, want it empty", out)
	}
	if !strings.Contains(err.Error(), "the file is gone") {
		t.Errorf("the error = %q, want it to carry the failure of the tool", err)
	}
}

func TestRenderContent(t *testing.T) {
	tests := []struct {
		name   string
		blocks []contentBlock
		want   string
	}{
		{
			name:   "text",
			blocks: []contentBlock{{Type: "text", Text: "hello"}},
			want:   "hello",
		},
		{
			name: "two texts",
			blocks: []contentBlock{
				{Type: "text", Text: "first"},
				{Type: "text", Text: "second"},
			},
			want: "first\nsecond",
		},
		{
			name:   "an image is described, not dropped",
			blocks: []contentBlock{{Type: "image", MimeType: "image/png"}},
			want:   "[image: image/png]",
		},
		{
			name:   "an audio block is described, not dropped",
			blocks: []contentBlock{{Type: "audio", MimeType: "audio/wav"}},
			want:   "[audio: audio/wav]",
		},
		{
			name:   "a resource link is described",
			blocks: []contentBlock{{Type: "resource_link", URI: "file:///tmp/a.txt"}},
			want:   "[resource: file:///tmp/a.txt]",
		},
		{
			name:   "a resource with text carries the text",
			blocks: []contentBlock{{Type: "resource", Text: "the contents"}},
			want:   "the contents",
		},
		{
			name:   "a resource without text is described",
			blocks: []contentBlock{{Type: "resource", URI: "file:///tmp/a.txt"}},
			want:   "[resource: file:///tmp/a.txt]",
		},
		{
			name:   "a block without a type is text",
			blocks: []contentBlock{{Text: "hello"}},
			want:   "hello",
		},
		{
			name:   "an empty text block is dropped",
			blocks: []contentBlock{{Type: "text", Text: ""}},
			want:   "",
		},
		{
			name:   "an unknown kind is described",
			blocks: []contentBlock{{Type: "something-new"}},
			want:   "[something-new]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := renderContent(tt.blocks); got != tt.want {
				t.Errorf("renderContent = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestChooseVersion(t *testing.T) {
	tests := []struct {
		name      string
		supported []string
		want      string
	}{
		{name: "nothing supported", supported: nil, want: VersionModern},
		{name: "the version of this build", supported: []string{VersionModern}, want: VersionModern},
		{
			name:      "the version of this build among others",
			supported: []string{"2025-06-18", VersionModern},
			want:      VersionModern,
		},
		{
			name:      "only versions this build does not know",
			supported: []string{"2027-01-01", "2026-01-01"},
			want:      "2027-01-01",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := chooseVersion(tt.supported); got != tt.want {
				t.Errorf("chooseVersion = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIDKey(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "a number", raw: "1", want: "n:1"},
		{name: "a string", raw: `"abc"`, want: "s:abc"},
		{name: "nothing", raw: "", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := idKey(json.RawMessage(tt.raw)); got != tt.want {
				t.Errorf("idKey = %q, want %q", got, tt.want)
			}
		})
	}
}

// idKey returns the key of a request id.

func TestStdioTransportAgainstAModernServer(t *testing.T) {
	transport, err := newStdioTransport(helperServer(t, "modern"))
	if err != nil {
		t.Fatalf("newStdioTransport: %v", err)
	}
	defer transport.close()

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if !client.modern {
		t.Error("the client did not detect the modern era")
	}

	list, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(list) != 1 || list[0].Name != "echo" {
		t.Fatalf("the tools = %v, want the echo", list)
	}

	out, err := client.Call(context.Background(), "echo", map[string]any{"text": "hello"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out != "echo: hello" {
		t.Errorf("the result = %q, want %q", out, "echo: hello")
	}
}

func TestStdioTransportAgainstALegacyServer(t *testing.T) {
	transport, err := newStdioTransport(helperServer(t, "legacy"))
	if err != nil {
		t.Fatalf("newStdioTransport: %v", err)
	}
	defer transport.close()

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if client.modern {
		t.Error("the client did not detect the legacy era")
	}

	out, err := client.Call(context.Background(), "echo", map[string]any{"text": "hello"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out != "echo: hello" {
		t.Errorf("the result = %q, want %q", out, "echo: hello")
	}
}

func TestClientKeepsTheLogOfTheServer(t *testing.T) {
	transport := modernServer()
	transport.logLines = []string{"the server says hello"}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	logs := client.Logs()
	if len(logs) != 1 || logs[0] != "the server says hello" {
		t.Errorf("the logs = %v, want the line of the server", logs)
	}
}

func TestToolsReportsAnErrorOfTheServer(t *testing.T) {
	transport := modernServer()
	transport.answers[methodToolsList] = []*message{
		errorResult(CodeInvalidParams, "the cursor is not known", nil),
	}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	list, err := client.Tools(context.Background())
	if err == nil {
		t.Fatalf("Tools returned the list %v, want an error", list)
	}
	if !strings.Contains(err.Error(), "the cursor is not known") {
		t.Errorf("the error = %q, want it to carry the error of the server", err)
	}
}

func TestCallReportsAnErrorOfTheServer(t *testing.T) {
	transport := modernServer()
	transport.answers[methodToolsCall] = []*message{
		errorResult(CodeInvalidParams, "the tool is not there", nil),
	}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	out, err := client.Call(context.Background(), "echo", nil)
	if err == nil {
		t.Fatalf("Call returned the result %q, want an error", out)
	}
	if !strings.Contains(err.Error(), "the tool is not there") {
		t.Errorf("the error = %q, want it to carry the error of the server", err)
	}
}

func TestNewClientFailsWhenTheConnectionBreaks(t *testing.T) {
	transport := &fakeTransport{fail: errors.New("the pipe is closed")}

	_, err := NewClient(context.Background(), transport)
	if err == nil {
		t.Fatal("NewClient returned no error, want one")
	}
	if !strings.Contains(err.Error(), "the pipe is closed") {
		t.Errorf("the error = %q, want it to carry the failure of the connection", err)
	}
}

func TestNewClientFailsWhenTheDiscoveryAnswerIsBroken(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodDiscover: {result("not an object")},
	}}

	_, err := NewClient(context.Background(), transport)
	if err == nil {
		t.Fatal("NewClient returned no error, want one")
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Errorf("the error = %q, want it to name the decoding", err)
	}
}

func TestNewClientFailsWhenTheVersionErrorCarriesNoData(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodDiscover: {errorResult(CodeUnsupportedVersion, "Unsupported protocol version", nil)},
	}}

	_, err := NewClient(context.Background(), transport)
	if err == nil {
		t.Fatal("NewClient returned no error, want one")
	}
	if !strings.Contains(err.Error(), "does not support the protocol version") {
		t.Errorf("the error = %q, want it to name the version", err)
	}
}

func TestNewClientFailsWhenTheHandshakeIsRefused(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodInitialize: {errorResult(CodeInvalidParams, "no handshake for you", nil)},
	}}

	_, err := NewClient(context.Background(), transport)
	if err == nil {
		t.Fatal("NewClient returned no error, want one")
	}
	if !strings.Contains(err.Error(), "refused the handshake") {
		t.Errorf("the error = %q, want it to name the handshake", err)
	}
}

func TestNewClientFailsWhenTheHandshakeAnswerIsBroken(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodInitialize: {result("not an object")},
	}}

	_, err := NewClient(context.Background(), transport)
	if err == nil {
		t.Fatal("NewClient returned no error, want one")
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Errorf("the error = %q, want it to name the decoding", err)
	}
}

func TestNewClientFailsWhenTheServerRefusesTheSecondVersion(t *testing.T) {
	// The server named a version, and it refuses that one as well.
	transport := &fakeTransport{answers: map[string][]*message{
		methodDiscover: {
			errorResult(CodeUnsupportedVersion, "Unsupported protocol version",
				unsupportedVersionData{Supported: []string{"2027-01-01"}, Requested: VersionModern}),
			errorResult(CodeUnsupportedVersion, "Unsupported protocol version",
				unsupportedVersionData{Supported: []string{"2027-01-01"}, Requested: "2027-01-01"}),
		},
	}}

	_, err := NewClient(context.Background(), transport)
	if err == nil {
		t.Fatal("NewClient returned no error, want one")
	}
	if !strings.Contains(err.Error(), "refused the protocol version") {
		t.Errorf("the error = %q, want it to name the version", err)
	}
}

func TestToolsReportsABrokenAnswer(t *testing.T) {
	transport := modernServer()
	transport.answers[methodToolsList] = []*message{result("not an object")}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	list, err := client.Tools(context.Background())
	if err == nil {
		t.Fatalf("Tools returned the list %v, want an error", list)
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Errorf("the error = %q, want it to name the decoding", err)
	}
}

func TestCallReportsABrokenAnswer(t *testing.T) {
	transport := modernServer()
	transport.answers[methodToolsCall] = []*message{result("not an object")}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	out, err := client.Call(context.Background(), "echo", nil)
	if err == nil {
		t.Fatalf("Call returned the result %q, want an error", out)
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Errorf("the error = %q, want it to name the decoding", err)
	}
}

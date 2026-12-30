// Copyright of the file: the tests of the manager of the MCP servers.

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

func TestManagerStartsTheServersAndRegistersTheirTools(t *testing.T) {
	registry := newTestRegistry()
	manager := NewManager([]Server{helperServer(t, "modern")}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	names := registry.Names()
	safeName := providerToolName("helper", "echo")
	if len(names) != 1 || names[0] != safeName {
		t.Fatalf("the tools = %v, want [%s]", names, safeName)
	}

	// The tool of the server is callable by its wire-safe name, while its
	// permission rules keep the documented server/tool spelling.
	tool, ok := registry.Get(safeName)
	if !ok {
		t.Fatal("the tool of the server is not registered")
	}
	if got := tool.(interface{ PermissionName() string }).PermissionName(); got != "helper/echo" {
		t.Errorf("permission name = %q, want helper/echo", got)
	}

	out, err := tool.Run(context.Background(), map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The output of a tool of a server is fenced: it is the text of a
	// third party and the model has to know it is data.
	if !strings.Contains(out, "echo: hi") {
		t.Errorf("the result = %q, want it to hold the output of the tool", out)
	}
	if !strings.HasPrefix(out, `<mcp_output server="helper" tool="echo">`) {
		t.Errorf("the result = %q, want the fence of the harness around it", out)
	}
	if !strings.HasSuffix(out, "</mcp_output>") {
		t.Errorf("the result = %q, want the fence of the harness closed", out)
	}

	if len(manager.Failures()) != 0 {
		t.Errorf("the failures = %v, want none", manager.Failures())
	}

	sessions := manager.Sessions()
	if len(sessions) != 1 {
		t.Fatalf("the sessions = %v, want one", sessions)
	}
	if sessions[0].Name != "helper" || sessions[0].Tools != 1 {
		t.Errorf("the session = %+v, want the helper with one tool", sessions[0])
	}

	_ = manager.Close()
}

func TestManagerReportsAServerThatDidNotComeUp(t *testing.T) {
	registry := newTestRegistry()

	broken := helperServer(t, "broken")
	broken.Name = "broken"

	manager := NewManager([]Server{broken, helperServer(t, "modern")}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	failures := manager.Failures()
	if len(failures) != 1 {
		t.Fatalf("the failures = %v, want one", failures)
	}
	if !strings.Contains(failures[0].Error(), "broken") {
		t.Errorf("the failure = %q, want it to name the server", failures[0])
	}

	// The other server still came up: one broken server does not stop
	// the session.
	names := registry.Names()
	if len(names) != 1 || names[0] != providerToolName("helper", "echo") {
		t.Fatalf("the tools = %v, want the tools of the server that came up", names)
	}

	_ = manager.Close()
}

func TestManagerSkipsADisabledServer(t *testing.T) {
	registry := newTestRegistry()

	disabled := helperServer(t, "modern")
	disabled.Disabled = true

	manager := NewManager([]Server{disabled}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if len(registry.Names()) != 0 {
		t.Errorf("the tools = %v, want none", registry.Names())
	}
	if len(manager.Failures()) != 0 {
		t.Errorf("the failures = %v, want none", manager.Failures())
	}
}

func TestManagerStartsTheServersOnlyOnce(t *testing.T) {
	registry := newTestRegistry()
	manager := NewManager([]Server{helperServer(t, "modern")}, registry, nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// The second start did not register the tools a second time: the
	// registry refuses a duplicate name, and the failure would be
	// reported.
	if len(manager.Failures()) != 0 {
		t.Errorf("the failures = %v, want none", manager.Failures())
	}

	_ = manager.Close()
}

func TestManagerCallToolResolvesANamespacedServerName(t *testing.T) {
	server := helperServer(t, "modern")
	server.Name = "my-plugin/helper"

	manager := NewManager([]Server{server}, newTestRegistry(), nil)
	defer manager.Close()

	out, failed, err := manager.CallTool(context.Background(), "my-plugin/helper/echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if failed {
		t.Errorf("CallTool reported an error result: %s", out)
	}
	if !strings.Contains(out, "echo: hi") {
		t.Errorf("the result = %q, want the echo of the helper", out)
	}
}

// TestManagerCallReadOnlyToolRefusesUnannotatedTools checks that the
// entry point wired for hook MCP handlers only calls tools the server
// annotated read-only: a hook handler has no approval boundary of its
// own, so a write tool must never run through it, annotated or not
// attempted silently — the call is refused before the server is asked.
func TestManagerCallReadOnlyToolRefusesUnannotatedTools(t *testing.T) {
	registry := newTestRegistry()
	transport := modernServer()
	transport.setTools(
		Tool{Name: "reader", Annotations: ToolAnnotations{ReadOnlyHint: true}},
		Tool{Name: "writer"},
	)
	manager, _, _ := fakeManager(t, registry, transport)
	defer manager.Close()

	out, failed, err := manager.CallReadOnlyTool(context.Background(), "fake/reader", map[string]any{})
	if err != nil {
		t.Fatalf("CallReadOnlyTool(reader): %v", err)
	}
	if failed {
		t.Errorf("CallReadOnlyTool(reader) reported an error result: %s", out)
	}

	calls := 0
	for _, req := range transport.requests {
		if req.Method == methodToolsCall {
			calls++
		}
	}

	if _, _, err := manager.CallReadOnlyTool(context.Background(), "fake/writer", map[string]any{}); err == nil {
		t.Fatal("CallReadOnlyTool(writer) succeeded, want a refusal for a tool without the read-only annotation")
	} else if !strings.Contains(err.Error(), "read-only") {
		t.Errorf("the refusal = %v, want it to name the read-only restriction", err)
	}
	after := 0
	for _, req := range transport.requests {
		if req.Method == methodToolsCall {
			after++
		}
	}
	if after != calls {
		t.Errorf("the refused writer call reached the server (%d calls, want %d)", after, calls)
	}

	// The ordinary entry point keeps its behavior for its remaining
	// callers: the restriction is on the hook path, not on the manager.
	if _, _, err := manager.CallTool(context.Background(), "fake/writer", map[string]any{}); err != nil {
		t.Errorf("CallTool(writer): %v", err)
	}
}

func TestResolveToolPrefersTheLongestServerName(t *testing.T) {
	short := &session{server: Server{Name: "my-plugin"}}
	long := &session{server: Server{Name: "my-plugin/helper"}}

	target, tool := resolveTool([]*session{short, long}, "my-plugin/helper/echo")
	if target != long || tool != "echo" {
		t.Errorf("resolveTool = (%v, %q), want the long server and echo", target, tool)
	}
	target, tool = resolveTool([]*session{long, short}, "my-plugin/echo")
	if target != short || tool != "echo" {
		t.Errorf("resolveTool = (%v, %q), want the short server and echo", target, tool)
	}
	if target, _ := resolveTool([]*session{short}, "other/echo"); target != nil {
		t.Errorf("resolveTool matched %v, want nil", target)
	}
}

func TestManagerCountsDeferredAndEagerTools(t *testing.T) {
	tests := []struct {
		name         string
		alwaysLoad   bool
		wantDeferred int
		wantEager    int
	}{
		{
			name:         "deferred by default",
			alwaysLoad:   false,
			wantDeferred: 1,
			wantEager:    0,
		},
		{
			name:         "always load",
			alwaysLoad:   true,
			wantDeferred: 0,
			wantEager:    1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := newTestRegistry()
			server := helperServer(t, "modern")
			server.AlwaysLoad = tt.alwaysLoad
			manager := NewManager([]Server{server}, registry, nil)
			defer manager.Close()

			if err := manager.Start(context.Background()); err != nil {
				t.Fatalf("Start: %v", err)
			}

			sessions := manager.Sessions()
			if len(sessions) != 1 {
				t.Fatalf("the sessions = %v, want one", sessions)
			}
			if sessions[0].DeferredTools != tt.wantDeferred || sessions[0].EagerTools != tt.wantEager {
				t.Errorf("the session = %+v, want %d deferred and %d eager",
					sessions[0], tt.wantDeferred, tt.wantEager)
			}

			tl, ok := registry.Get(providerToolName("helper", "echo"))
			if !ok {
				t.Fatal("the tool of the server is not registered")
			}
			if got := tools.IsDeferred(tl); got != !tt.alwaysLoad {
				t.Errorf("IsDeferred = %v, want %v", got, !tt.alwaysLoad)
			}
		})
	}
}

func TestManagerExposesDeferredAndConcurrencyFlagsFromAServer(t *testing.T) {
	list := []Tool{
		{
			Name:        "reader",
			Description: "Reads a record",
			InputSchema: map[string]any{"type": "object"},
			Annotations: ToolAnnotations{ReadOnlyHint: true},
		},
		{
			Name:        "writer",
			Description: "Writes a record",
			InputSchema: map[string]any{"type": "object"},
		},
	}

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var req message
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("content-type", "application/json")
		if req.Method == methodDiscover {
			_ = json.NewEncoder(w).Encode(message{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: mustJSON(discoverResult{
					ResultType:        "complete",
					SupportedVersions: []string{VersionModern},
					Capabilities:      map[string]any{"tools": map[string]any{}},
				}),
			})
			return
		}
		if req.Method == methodToolsList {
			_ = json.NewEncoder(w).Encode(message{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: mustJSON(listResult{
					ResultType: "complete",
					Tools:      list,
				}),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(message{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: CodeMethodNotFound, Message: "unknown method " + req.Method},
		})
	})

	cases := []struct {
		name       string
		alwaysLoad bool
	}{
		{name: "normal server defers its tools", alwaysLoad: false},
		{name: "always load serves its tools eagerly", alwaysLoad: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registry := newTestRegistry()
			server := Server{Name: "fake", Type: "http", URL: url, AlwaysLoad: tc.alwaysLoad}
			manager := NewManager([]Server{server}, registry, nil)
			defer manager.Close()

			if err := manager.Start(context.Background()); err != nil {
				t.Fatalf("Start: %v", err)
			}
			if failures := manager.Failures(); len(failures) != 0 {
				t.Fatalf("failures = %v, want none", failures)
			}

			reader, ok := registry.Get(providerToolName("fake", "reader"))
			if !ok {
				t.Fatal("the reader tool of the server is not registered")
			}
			if got, want := tools.IsDeferred(reader), !tc.alwaysLoad; got != want {
				t.Errorf("reader IsDeferred = %v, want %v", got, want)
			}
			if got := tools.IsConcurrencySafe(reader, map[string]any{}); !got {
				t.Error("reader IsConcurrencySafe = false, want true from readOnlyHint")
			}
			if got := tools.IsConcurrencySafe(reader, nil); !got {
				t.Error("reader IsConcurrencySafe(nil) = false, want true from readOnlyHint")
			}

			writer, ok := registry.Get(providerToolName("fake", "writer"))
			if !ok {
				t.Fatal("the writer tool of the server is not registered")
			}
			if got, want := tools.IsDeferred(writer), !tc.alwaysLoad; got != want {
				t.Errorf("writer IsDeferred = %v, want %v", got, want)
			}
			if got := tools.IsConcurrencySafe(writer, map[string]any{}); got {
				t.Error("writer IsConcurrencySafe = true, want false without readOnlyHint")
			}
		})
	}
}

// fakeManager returns a manager with one session over a fake transport, the
// way Start would leave it, without starting a server.
func fakeManager(t *testing.T, registry *tools.Registry, transport *fakeTransport) (*Manager, Server, *Client) {
	t.Helper()

	server := Server{Name: "fake", Type: "http", URL: "https://example.com/mcp"}
	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	list, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}

	exposed := exposeTools(server, client, list)
	toolNames := make(map[string]bool, len(list))
	for _, def := range list {
		toolNames[def.Name] = true
	}
	for _, tl := range exposed {
		if err := registry.Register(tl); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	manager := NewManager([]Server{server}, registry, nil)
	// The manager is already started: CallTool must not try to start the
	// fake server over the network.
	manager.started = true
	close(manager.startReady)
	manager.sessions = []*session{{
		server:    server,
		client:    client,
		tools:     exposed,
		toolNames: toolNames,
	}}

	return manager, server, client
}

func TestManagerRefreshToolsSwapsTheToolsOfAServer(t *testing.T) {
	registry := newTestRegistry()
	transport := modernServer()
	transport.setTools(Tool{Name: "alpha"}, Tool{Name: "beta"})

	manager, server, client := fakeManager(t, registry, transport)

	initial := []string{providerToolName("fake", "alpha"), providerToolName("fake", "beta")}
	if got := registry.Names(); !slices.Equal(got, initial) {
		t.Fatalf("the initial tools = %v, want %v", got, initial)
	}

	transport.setTools(Tool{Name: "beta"}, Tool{Name: "gamma"})
	manager.refreshTools(server, client)

	want := []string{providerToolName("fake", "beta"), providerToolName("fake", "gamma")}
	if got := registry.Names(); !slices.Equal(got, want) {
		t.Errorf("the refreshed tools = %v, want %v", got, want)
	}
	if _, ok := registry.Get(providerToolName("fake", "alpha")); ok {
		t.Error("the removed tool is still registered")
	}

	sessions := manager.Sessions()
	if len(sessions) != 1 || sessions[0].Tools != 2 || sessions[0].DeferredTools != 2 || sessions[0].EagerTools != 0 {
		t.Errorf("the session = %+v, want two deferred tools", sessions)
	}

	// The session knows the new tool and forgot the removed one.
	if _, _, err := manager.CallTool(context.Background(), "fake/gamma", map[string]any{}); err != nil {
		t.Errorf("CallTool of the new tool: %v", err)
	}
	if _, _, err := manager.CallTool(context.Background(), "fake/alpha", map[string]any{}); err == nil || !strings.Contains(err.Error(), "has no tool") {
		t.Errorf("CallTool of the removed tool = %v, want the server to have no tool", err)
	}
}

func TestManagerRefreshToolsWithoutASessionReplacesTheRegisteredTools(t *testing.T) {
	registry := newTestRegistry()
	transport := modernServer()
	transport.setTools(Tool{Name: "alpha"}, Tool{Name: "beta"})

	server := Server{Name: "fake", Type: "http", URL: "https://example.com/mcp"}
	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	list, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}

	// A tool of another server is registered beside the tools of the fake
	// server and must survive the refresh.
	other := exposeTools(Server{Name: "other"}, &Client{}, []Tool{{Name: "keep"}})
	for _, tl := range append(other, exposeTools(server, client, list)...) {
		if err := registry.Register(tl); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	manager := NewManager([]Server{server}, registry, nil)
	// The notification arrived before Start appended the session to the
	// manager: the session list is empty and only the registry holds the
	// old tools.
	transport.setTools(Tool{Name: "beta"}, Tool{Name: "gamma"})
	manager.refreshTools(server, client)

	want := []string{
		providerToolName("other", "keep"),
		providerToolName("fake", "beta"),
		providerToolName("fake", "gamma"),
	}
	if got := registry.Names(); !slices.Equal(got, want) {
		t.Errorf("the refreshed tools = %v, want %v", got, want)
	}
	if _, ok := registry.Get(providerToolName("fake", "alpha")); ok {
		t.Error("the removed tool is still registered")
	}
}

// TestManagerCallToolAndRefreshToolsRunConcurrently runs CallTool on one
// goroutine while another repeatedly refreshes the tools of the same server.
//
// Each goroutine gets its own client over its own fake transport, so the
// only shared state under test is the manager's session; the membership of
// the tool name must be read under the same lock that a refresh writes it
// with. Run under -race.
func TestManagerCallToolAndRefreshToolsRunConcurrently(t *testing.T) {
	registry := newTestRegistry()
	server := Server{Name: "fake", Type: "http", URL: "https://example.com/mcp"}

	callTransport := modernServer()
	callTransport.setTools(Tool{Name: "alpha"}, Tool{Name: "beta"})
	callClient, err := NewClient(context.Background(), callTransport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	list, err := callClient.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	exposed := exposeTools(server, callClient, list)
	toolNames := make(map[string]bool, len(list))
	for _, def := range list {
		toolNames[def.Name] = true
	}
	for _, tl := range exposed {
		if err := registry.Register(tl); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	refreshTransport := modernServer()
	refreshTransport.setTools(Tool{Name: "alpha"}, Tool{Name: "beta"})
	refreshClient, err := NewClient(context.Background(), refreshTransport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	manager := NewManager([]Server{server}, registry, nil)
	manager.started = true
	close(manager.startReady)
	manager.sessions = []*session{{
		server:    server,
		client:    callClient,
		tools:     exposed,
		toolNames: toolNames,
	}}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := 0; i < 200; i++ {
			manager.refreshTools(server, refreshClient)
		}
	}()

	calls := 0
loop:
	for {
		if _, _, err := manager.CallTool(context.Background(), "fake/alpha", map[string]any{}); err != nil {
			t.Errorf("CallTool during a refresh: %v", err)
		}
		calls++
		select {
		case <-done:
			wg.Wait()
			break loop
		default:
		}
	}
	if calls == 0 {
		t.Fatal("CallTool was never called")
	}

	if failures := manager.Failures(); len(failures) != 0 {
		t.Errorf("the failures = %v, want none", failures)
	}
	sessions := manager.Sessions()
	if len(sessions) != 1 || sessions[0].Tools != 2 {
		t.Errorf("the sessions = %+v, want one with two tools", sessions)
	}
	want := []string{
		providerToolName("fake", "alpha"),
		providerToolName("fake", "beta"),
	}
	if got := registry.Names(); !slices.Equal(got, want) {
		t.Errorf("the final tools = %v, want %v", got, want)
	}
	if _, _, err := manager.CallTool(context.Background(), "fake/beta", nil); err != nil {
		t.Errorf("CallTool of the final tool: %v", err)
	}
}

func TestDisplayOwnedByPrefersTheLongestServerName(t *testing.T) {
	names := []string{"plugin", "plugin/demo"}
	tests := []struct {
		name    string
		display string
		server  string
		want    bool
	}{
		{name: "nested tool belongs to the nested server", display: "plugin/demo/tool", server: "plugin/demo", want: true},
		{name: "outer server does not own the nested tool", display: "plugin/demo/tool", server: "plugin", want: false},
		{name: "outer server owns its own tool", display: "plugin/other", server: "plugin", want: true},
		{name: "nested server does not own the outer tool", display: "plugin/other", server: "plugin/demo", want: false},
		{name: "an unrelated display name is owned by nobody", display: "other/tool", server: "plugin", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := displayOwnedBy(tt.display, tt.server, names); got != tt.want {
				t.Errorf("displayOwnedBy(%q, %q) = %v, want %v", tt.display, tt.server, got, tt.want)
			}
		})
	}
}

func TestManagerRefreshToolsWithoutASessionKeepsTheToolsOfALongerServer(t *testing.T) {
	registry := newTestRegistry()
	transport := modernServer()
	server := Server{Name: "plugin", Type: "http", URL: "https://example.com/mcp"}
	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	transport.setTools(Tool{Name: "other"})
	list, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	pluginTools := exposeTools(server, client, list)

	nested := Server{Name: "plugin/demo", Type: "http", URL: "https://example.com/mcp"}
	nestedTools := exposeTools(nested, client, []Tool{{Name: "tool"}})
	for _, tl := range append(pluginTools, nestedTools...) {
		if err := registry.Register(tl); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	manager := NewManager([]Server{server, nested}, registry, nil)
	// The notification of "plugin" arrived before Start appended a session:
	// only the registry holds the old tools, and the refresh must not collect
	// the tool of "plugin/demo" as its own.
	transport.setTools(Tool{Name: "fresh"})
	manager.refreshTools(server, client)

	want := []string{
		providerToolName("plugin/demo", "tool"),
		providerToolName("plugin", "fresh"),
	}
	if got := registry.Names(); !slices.Equal(got, want) {
		t.Errorf("after the refresh of plugin the tools = %v, want %v", got, want)
	}

	// The refresh of the nested server replaces its own tool only.
	transport.setTools(Tool{Name: "tool2"})
	manager.refreshTools(nested, client)
	want = []string{
		providerToolName("plugin", "fresh"),
		providerToolName("plugin/demo", "tool2"),
	}
	if got := registry.Names(); !slices.Equal(got, want) {
		t.Errorf("after the refresh of plugin/demo the tools = %v, want %v", got, want)
	}
}

func TestManagerRefreshToolsReportsAFailure(t *testing.T) {
	registry := newTestRegistry()
	transport := modernServer()
	transport.setTools(Tool{Name: "alpha"})

	manager, server, client := fakeManager(t, registry, transport)

	transport.fail = errors.New("the pipe is closed")
	manager.refreshTools(server, client)

	failures := manager.Failures()
	if len(failures) != 1 {
		t.Fatalf("the failures = %v, want one", failures)
	}
	if !strings.Contains(failures[0].Error(), "refresh the tools of the MCP server") ||
		!strings.Contains(failures[0].Error(), "fake") {
		t.Errorf("the failure = %q, want it to name the refresh and the server", failures[0])
	}
	if got := registry.Names(); !slices.Equal(got, []string{providerToolName("fake", "alpha")}) {
		t.Errorf("the tools = %v, want them unchanged", got)
	}
}

func TestManagerCatalogBlock(t *testing.T) {
	withoutRegistry := NewManager(nil, nil, nil)
	if got := withoutRegistry.CatalogBlock(); got != "" {
		t.Errorf("CatalogBlock without a registry = %q, want empty", got)
	}

	registry := newTestRegistry()
	client := &Client{}
	deferred := exposeTools(Server{Name: "fake"}, client, []Tool{{Name: "alpha", Description: "Reads a thing"}})
	eager := exposeTools(Server{Name: "eager", AlwaysLoad: true}, client, []Tool{{Name: "beta"}})
	for _, tl := range append(deferred, eager...) {
		if err := registry.Register(tl); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	manager := NewManager(nil, registry, nil)
	catalog := manager.CatalogBlock()
	if catalog == "" {
		t.Fatal("the catalog is empty, want the deferred tool")
	}
	if !strings.Contains(catalog, "fake/alpha") {
		t.Errorf("the catalog = %q, want it to name fake/alpha", catalog)
	}
	if strings.Contains(catalog, "eager/beta") {
		t.Errorf("the catalog = %q, want no eager tool", catalog)
	}

	manager.SetLoaded(func(name string) bool { return name == providerToolName("fake", "alpha") })
	if got := manager.CatalogBlock(); strings.Contains(got, "fake/alpha") {
		t.Errorf("the catalog = %q, want the loaded tool gone", got)
	}
}

func TestManagerRefreshesTheToolsAfterAListChangedNotification(t *testing.T) {
	registry := newTestRegistry()
	manager := NewManager([]Server{helperServer(t, "changing")}, registry, nil)
	defer manager.Close()

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	initial := []string{providerToolName("helper", "alpha"), providerToolName("helper", "beta")}
	if got := registry.Names(); !slices.Equal(got, initial) {
		t.Fatalf("the initial tools = %v, want %v", got, initial)
	}

	// The call of alpha makes the server change its list and emit
	// notifications/tools/list_changed.
	if _, failed, err := manager.CallTool(context.Background(), "helper/alpha", map[string]any{}); err != nil || failed {
		t.Fatalf("CallTool = (failed %v, err %v), want the call of alpha", failed, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		sessions := manager.Sessions()
		if len(sessions) == 1 && sessions[0].Tools == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the tools were not refreshed: the sessions = %+v", sessions)
		}
		time.Sleep(10 * time.Millisecond)
	}

	want := []string{
		providerToolName("helper", "beta"),
		providerToolName("helper", "gamma"),
		providerToolName("helper", "delta"),
	}
	if got := registry.Names(); !slices.Equal(got, want) {
		t.Errorf("the refreshed tools = %v, want %v", got, want)
	}

	sessions := manager.Sessions()
	if sessions[0].DeferredTools != 3 || sessions[0].EagerTools != 0 {
		t.Errorf("the session = %+v, want three deferred tools", sessions[0])
	}

	if _, _, err := manager.CallTool(context.Background(), "helper/alpha", nil); err == nil || !strings.Contains(err.Error(), "has no tool") {
		t.Errorf("the call of the removed tool = %v, want the server to have no tool", err)
	}
	out, failed, err := manager.CallTool(context.Background(), "helper/gamma", map[string]any{})
	if err != nil || failed || !strings.Contains(out, "gamma called") {
		t.Errorf("the call of the new tool = (%q, %v, %v), want the answer of gamma", out, failed, err)
	}
}

func TestManagerScheduleRefreshSingleFlight(t *testing.T) {
	registry := newTestRegistry()
	transport := modernServer()
	transport.setTools(Tool{Name: "alpha"}, Tool{Name: "beta"})

	manager, server, client := fakeManager(t, registry, transport)

	gate := make(chan struct{})
	transport.blockTools = gate
	before := transport.toolsListCalls.Load()

	transport.setTools(Tool{Name: "beta"}, Tool{Name: "gamma"})
	manager.scheduleRefresh(server, client)

	deadline := time.Now().Add(2 * time.Second)
	for transport.toolsListCalls.Load() == before {
		if time.Now().After(deadline) {
			t.Fatal("the scheduled refresh did not send tools/list")
		}
		time.Sleep(time.Millisecond)
	}

	// More notifications while the refresh is in flight are dropped.
	manager.scheduleRefresh(server, client)
	manager.scheduleRefresh(server, client)

	close(gate)

	deadline = time.Now().Add(2 * time.Second)
	for {
		manager.mu.Lock()
		active := len(manager.refreshActive)
		manager.mu.Unlock()
		_, hasGamma := registry.Get(providerToolName("fake", "gamma"))
		if active == 0 && hasGamma {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the scheduled refresh did not finish: active=%d hasGamma=%v", active, hasGamma)
		}
		time.Sleep(time.Millisecond)
	}

	if got := transport.toolsListCalls.Load(); got != before+1 {
		t.Errorf("tools/list calls = %d, want %d", got, before+1)
	}
}

func TestManagerConcurrentStartWaitsForTheServers(t *testing.T) {
	list := []Tool{{Name: "reader", InputSchema: map[string]any{"type": "object"}}}
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var req message
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("content-type", "application/json")
		if req.Method == methodDiscover {
			_ = json.NewEncoder(w).Encode(message{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: mustJSON(discoverResult{
					ResultType:        "complete",
					SupportedVersions: []string{VersionModern},
					Capabilities:      map[string]any{"tools": map[string]any{}},
				}),
			})
			return
		}
		if req.Method == methodToolsList {
			time.Sleep(20 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(message{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: mustJSON(listResult{
					ResultType: "complete",
					Tools:      list,
				}),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(message{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: CodeMethodNotFound, Message: "unknown method " + req.Method},
		})
	})

	registry := newTestRegistry()
	manager := NewManager([]Server{{Name: "fake", Type: "http", URL: url}}, registry, nil)
	defer manager.Close()

	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	missing := make(chan struct{}, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := manager.Start(context.Background()); err != nil {
				errs <- err
				return
			}
			if _, ok := registry.Get(providerToolName("fake", "reader")); !ok {
				missing <- struct{}{}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("Start: %v", err)
	}
	if got := len(missing); got != 0 {
		t.Errorf("%d of %d callers saw the registry without the server's tools", got, callers)
	}
	if len(manager.Failures()) != 0 {
		t.Errorf("the failures = %v, want none", manager.Failures())
	}
}

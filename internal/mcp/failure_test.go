package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

func TestAnEmptyHTTPAnswerIsReportedNotAPanic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	manager := NewManager([]Server{{
		Name: "empty", Type: "http", URL: server.URL,
	}}, tools.NewRegistry(), nil)
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(manager.Failures()) == 0 {
		t.Fatal("an empty server answer was not reported")
	}
}

func TestAStreamedErrorIsNotAnAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32603,\"message\":\"boom\"}}\n\n")
	}))
	defer server.Close()

	transport := newHTTPTransport(Server{URL: server.URL})
	transport.setProtocolVersion(VersionLegacy)
	msg, err := transport.request(context.Background(), &message{
		JSONRPC: "2.0", ID: []byte(`1`), Method: methodToolsList,
	})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if msg.Error == nil || !strings.Contains(msg.Error.Error(), "boom") {
		t.Fatalf("the answer = %+v, want the server error", msg)
	}
}

func TestTheHTTPTransportSendsTheNegotiatedVersion(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("MCP-Protocol-Version")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer server.Close()

	transport := newHTTPTransport(Server{URL: server.URL})
	transport.setProtocolVersion(VersionLegacy)
	if _, err := transport.request(context.Background(), &message{
		JSONRPC: "2.0", ID: []byte(`1`), Method: methodToolsList,
	}); err != nil {
		t.Fatalf("request: %v", err)
	}
	if got != VersionLegacy {
		t.Errorf("protocol header = %q, want %q", got, VersionLegacy)
	}
}

func TestStructuredContentWithoutTextIsRendered(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req message
		_ = json.NewDecoder(r.Body).Decode(&req)
		id := string(req.ID)
		switch req.Method {
		case methodDiscover:
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"supportedVersions":["%s"]}}`, id, VersionModern)
		case methodToolsList:
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"structured","inputSchema":{"type":"object"}}]}}`, id)
		case methodToolsCall:
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"structuredContent":{"answer":42}}}`, id)
		}
	}))
	defer server.Close()

	transport := newHTTPTransport(Server{URL: server.URL})
	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	out, err := client.Call(context.Background(), "structured", map[string]any{})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !strings.Contains(out, "42") {
		t.Errorf("the structured result = %q, want the answer", out)
	}
}

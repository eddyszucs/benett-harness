package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// httpTestServer starts a server for the HTTP transport and returns its
// URL. The server is closed when the test ends.
func httpTestServer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return srv.URL
}

// httpTestRequest returns a request a client of the modern era sends.
func httpTestRequest(method string, params map[string]any) *message {
	return &message{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Method:  method,
		Params:  params,
	}
}

func TestHTTPTransportSendsTheRequestItBuilds(t *testing.T) {
	var gotMethod string
	var gotHeader http.Header
	var gotBody []byte

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotHeader = r.Header.Clone()
		gotBody, _ = io.ReadAll(r.Body)

		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})

	transport := newHTTPTransport(Server{
		URL:     url,
		Headers: map[string]string{"Authorization": "Bearer token"},
	})

	_, err := transport.request(context.Background(), httpTestRequest(methodToolsCall, map[string]any{
		"name": "echo",
		"_meta": map[string]any{
			metaProtocolVersion: VersionModern,
		},
	}))
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("the method = %q, want %q", gotMethod, http.MethodPost)
	}

	// The protocol mirrors the method and the name of the tool into the
	// headers, so an intermediary can route the request without reading
	// the body.
	want := map[string]string{
		"Content-Type":         "application/json",
		"Accept":               "application/json, text/event-stream",
		"Authorization":        "Bearer token",
		"Mcp-Method":           methodToolsCall,
		"Mcp-Name":             "echo",
		"MCP-Protocol-Version": VersionModern,
	}
	for name, value := range want {
		if got := gotHeader.Get(name); got != value {
			t.Errorf("the header %s = %q, want %q", name, got, value)
		}
	}

	var sent map[string]any
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("decode the body: %v", err)
	}
	if sent["jsonrpc"] != "2.0" {
		t.Errorf("the jsonrpc of the body = %v, want 2.0", sent["jsonrpc"])
	}
	if sent["method"] != methodToolsCall {
		t.Errorf("the method of the body = %v, want %q", sent["method"], methodToolsCall)
	}
	if sent["id"] != float64(1) {
		t.Errorf("the id of the body = %v, want 1", sent["id"])
	}
}

func TestHTTPTransportLeavesTheHeadersItHasNothingToSay(t *testing.T) {
	var gotHeader http.Header

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()

		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})

	transport := newHTTPTransport(Server{URL: url})

	// A request without a name and without metadata says nothing about
	// the tool it is about, and the version of a legacy request is not
	// declared at all.
	if _, err := transport.request(context.Background(), httpTestRequest(methodToolsList, map[string]any{})); err != nil {
		t.Fatalf("request: %v", err)
	}

	for _, name := range []string{"Mcp-Name", "MCP-Protocol-Version", "Mcp-Session-Id"} {
		if got := gotHeader.Get(name); got != "" {
			t.Errorf("the header %s = %q, want it to be absent", name, got)
		}
	}
	if got := gotHeader.Get("Mcp-Method"); got != methodToolsList {
		t.Errorf("the header Mcp-Method = %q, want %q", got, methodToolsList)
	}
}

func TestHTTPTransportReadsTheAnswerOfTheServer(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        string
		wantID      string
		wantErr     string
	}{
		{
			name:        "a json answer",
			contentType: "application/json",
			body:        `{"jsonrpc":"2.0","id":7,"result":{"value":42}}`,
			wantID:      "7",
		},
		{
			name:        "an answer in a stream of events",
			contentType: "text/event-stream",
			body:        "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":8,\"result\":{\"value\":42}}\n\n",
			wantID:      "8",
		},
		{
			name:        "an empty answer",
			contentType: "application/json",
			body:        "",
			wantErr:     "empty body",
		},
		{
			name:        "an answer that is not json",
			contentType: "application/json",
			body:        "this is not an answer",
			wantErr:     "read the answer of the MCP server",
		},
		{
			name:        "an event that is not json",
			contentType: "text/event-stream",
			body:        "data: this is not an answer\n\n",
			wantErr:     "decode the MCP message",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", tt.contentType)
				fmt.Fprint(w, tt.body)
			})

			transport := newHTTPTransport(Server{URL: url})

			msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("the request returned the message %v, want the error %q", msg, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("the error = %q, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			if tt.wantID == "" {
				if msg != nil {
					t.Errorf("the message = %v, want none", msg)
				}
				return
			}
			if msg == nil {
				t.Fatal("the request returned no message, want the answer of the server")
			}
			if got := string(msg.ID); got != tt.wantID {
				t.Errorf("the id = %q, want %q", got, tt.wantID)
			}
		})
	}
}

func TestHTTPTransportReadsTheAnswerOfTheLastEvent(t *testing.T) {
	// A stream that ends without a blank line still carries its answer.
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"id\":9,\"result\":{}}\n")
	})

	transport := newHTTPTransport(Server{URL: url})

	msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if msg == nil {
		t.Fatal("the request returned no message, want the answer of the server")
	}
	if got := string(msg.ID); got != "9" {
		t.Errorf("the id = %q, want %q", got, "9")
	}
}

func TestHTTPTransportDropsTheNotificationsOfAStream(t *testing.T) {
	// A notification of the stream carries no id, so it is not the answer
	// of the request.
	body := ": a keep alive\n" +
		"data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{}}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":10,\"result\":{}}\n\n"

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, body)
	})

	transport := newHTTPTransport(Server{URL: url})

	msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if msg == nil {
		t.Fatal("the request returned no message, want the answer of the server")
	}
	if got := string(msg.ID); got != "10" {
		t.Errorf("the id = %q, want %q", got, "10")
	}
}

func TestHTTPTransportReportsTheNotificationsOfAStream(t *testing.T) {
	var _ notificationSource = (*httpTransport)(nil)

	body := "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\",\"params\":{}}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":11,\"result\":{}}\n\n"

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, body)
	})

	transport := newHTTPTransport(Server{URL: url})
	var got []string
	transport.setNotificationHandler(func(method string) {
		got = append(got, method)
	})

	msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if msg == nil || string(msg.ID) != "11" {
		t.Fatalf("the answer = %v, want the message 11", msg)
	}
	if len(got) != 1 || got[0] != methodToolsListChanged {
		t.Errorf("the notifications = %v, want [%s]", got, methodToolsListChanged)
	}
}

func TestHTTPTransportAcceptsANotification(t *testing.T) {
	// A notification is accepted with 202 and carries no answer.
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})

	transport := newHTTPTransport(Server{URL: url})

	if err := transport.notify(context.Background(), methodInitialized, map[string]any{}); err != nil {
		t.Fatalf("notify: %v", err)
	}
}

// TestTheClientReportsAServerThatAcceptsARequestWithoutAnAnswer checks that
// a third-party server that answers 202 to a request is an error and not a
// crash.
//
// A 202 is the answer of a notification, and a request has to carry an
// answer. The transport used to hand no message back, and the client read
// that message right away and died with a panic: one server that answers
// 202 took the whole session down.
func TestTheClientReportsAServerThatAcceptsARequestWithoutAnAnswer(t *testing.T) {
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})

	transport := newHTTPTransport(Server{URL: url})

	_, err := NewClient(context.Background(), transport)
	if err == nil {
		t.Fatal("the client accepted a server that answered a request with nothing")
	}
	if !strings.Contains(err.Error(), "without answering") {
		t.Fatalf("the error is %q, want it to say that the server answered nothing", err)
	}
}

func TestHTTPTransportRefusesAnErrorStatus(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{name: "not found", status: http.StatusNotFound, body: "no such endpoint"},
		{name: "unauthorized", status: http.StatusUnauthorized, body: "no key"},
		{name: "the server is broken", status: http.StatusInternalServerError, body: "overloaded"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			})

			transport := newHTTPTransport(Server{URL: url})

			msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
			if err == nil {
				t.Fatalf("the request returned the message %v, want an error", msg)
			}
			if !strings.Contains(err.Error(), fmt.Sprint(tt.status)) {
				t.Errorf("the error = %q, want it to name the status %d", err, tt.status)
			}
			if !strings.Contains(err.Error(), tt.body) {
				t.Errorf("the error = %q, want it to carry the answer of the server", err)
			}
		})
	}
}

func TestHTTPTransportRemembersTheSessionOfTheServer(t *testing.T) {
	var sessions []string

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		sessions = append(sessions, r.Header.Get("Mcp-Session-Id"))

		w.Header().Set("Mcp-Session-Id", "session-1")
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})

	transport := newHTTPTransport(Server{URL: url})

	for i := 0; i < 2; i++ {
		if _, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil)); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}

	if len(sessions) != 2 {
		t.Fatalf("the server got %d requests, want two", len(sessions))
	}
	if sessions[0] != "" {
		t.Errorf("the first request carried the session %q, want none", sessions[0])
	}
	// A legacy server assigns a session with the answer and expects it
	// on every later request.
	if sessions[1] != "session-1" {
		t.Errorf("the second request carried the session %q, want %q", sessions[1], "session-1")
	}
}

func TestHTTPTransportTimesOut(t *testing.T) {
	release := make(chan struct{})

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
	})

	// The cleanup is registered after the server, so it runs before the
	// server is closed: the close waits for the requests that are still
	// running, and the handler waits for this channel.
	t.Cleanup(func() { close(release) })

	transport := newHTTPTransport(Server{URL: url})
	transport.client.Timeout = 50 * time.Millisecond

	msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err == nil {
		t.Fatalf("the request returned the message %v, want a timeout", msg)
	}
	if !strings.Contains(err.Error(), "call the MCP server") {
		t.Errorf("the error = %q, want it to name the call", err)
	}
}

func TestHTTPTransportHasATimeout(t *testing.T) {
	transport := newHTTPTransport(Server{URL: "https://example.com/mcp"})

	if transport.client.Timeout != httpTimeout {
		t.Errorf("the timeout of the client = %v, want %v", transport.client.Timeout, httpTimeout)
	}
}

func TestHTTPTransportFailsOnACancelledContext(t *testing.T) {
	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})

	transport := newHTTPTransport(Server{URL: url})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	msg, err := transport.request(ctx, httpTestRequest(methodToolsList, nil))
	if err == nil {
		t.Fatalf("the request returned the message %v, want an error", msg)
	}
	if !strings.Contains(err.Error(), "call the MCP server") {
		t.Errorf("the error = %q, want it to name the call", err)
	}
}

func TestHTTPTransportRefusesAnAnswerThatIsTooLarge(t *testing.T) {
	// The client reads at most maxHTTPBodyBytes. An answer that does not
	// fit is cut, and the cut answer does not parse: the tool result of a
	// server may be large, but not that large.
	body := `{"jsonrpc":"2.0","id":1,"result":{"padding":"` + strings.Repeat("a", maxHTTPBodyBytes) + `"}}`

	url := httpTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, body)
	})

	transport := newHTTPTransport(Server{URL: url})

	msg, err := transport.request(context.Background(), httpTestRequest(methodToolsList, nil))
	if err == nil {
		t.Fatalf("the request returned the message %v, want an error", msg)
	}
	if !strings.Contains(err.Error(), "read the answer of the MCP server") {
		t.Errorf("the error = %q, want it to name the answer", err)
	}
}

func TestHTTPTransportHasNoLogAndCloses(t *testing.T) {
	transport := newHTTPTransport(Server{URL: "https://example.com/mcp"})

	// A server over HTTP has no standard streams: it has no log channel.
	if logs := transport.logs(); logs != nil {
		t.Errorf("the logs = %v, want none", logs)
	}
	if err := transport.close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestRequestVersion(t *testing.T) {
	tests := []struct {
		name string
		msg  *message
		want string
	}{
		{
			name: "no parameters at all",
			msg:  &message{},
			want: "",
		},
		{
			name: "parameters without metadata",
			msg:  &message{Params: map[string]any{"name": "echo"}},
			want: "",
		},
		{
			name: "metadata that is not an object",
			msg:  &message{Params: map[string]any{"_meta": "nonsense"}},
			want: "",
		},
		{
			name: "metadata without a version",
			msg:  &message{Params: map[string]any{"_meta": map[string]any{}}},
			want: "",
		},
		{
			name: "the version of the modern era",
			msg: &message{Params: map[string]any{
				"_meta": map[string]any{metaProtocolVersion: VersionModern},
			}},
			want: VersionModern,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requestVersion(tt.msg); got != tt.want {
				t.Errorf("requestVersion = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParamsName(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{name: "no parameters at all", params: nil, want: ""},
		{name: "parameters without a name", params: map[string]any{"cursor": "next"}, want: ""},
		{name: "a name that is not a string", params: map[string]any{"name": 42}, want: ""},
		{name: "the name of the tool", params: map[string]any{"name": "echo"}, want: "echo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := paramsName(tt.params); got != tt.want {
				t.Errorf("paramsName = %q, want %q", got, tt.want)
			}
		})
	}
}

// failingReader is a reader that never delivers anything.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("the reader is broken")
}

func TestReadSnippet(t *testing.T) {
	tests := []struct {
		name string
		body io.Reader
		want string
	}{
		{
			name: "a short body",
			body: strings.NewReader("  the server is broken  "),
			want: "the server is broken",
		},
		{
			name: "a body that cannot be read",
			body: failingReader{},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := readSnippet(tt.body); got != tt.want {
				t.Errorf("readSnippet = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReadSnippetCutsALongBody(t *testing.T) {
	// A gateway that answers with a page of HTML must not flood the
	// terminal: the snippet of the error is cut.
	got := readSnippet(strings.NewReader(strings.Repeat("a", 600)))

	// The ellipsis is one character and three bytes, so the length of
	// the snippet is counted in characters.
	if runes := len([]rune(got)); runes != 501 {
		t.Fatalf("the length of the snippet = %d characters, want 501 (500 characters and the ellipsis)", runes)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("the snippet = %q, want it to end with an ellipsis", got)
	}
}

package mcp

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/httpguard"
)

// The limits of the HTTP transport.
const (
	// maxHTTPBodyBytes is the size of the largest response the client
	// reads. A tool result of a server may be large.
	maxHTTPBodyBytes = 8 * 1024 * 1024

	// httpTimeout is the time a single request may take.
	httpTimeout = 5 * time.Minute
)

// httpTransport speaks to a server over the streamable HTTP transport.
//
// Every message is its own POST. The server answers with a JSON object or
// with a stream of server-sent events that ends with the answer.
type httpTransport struct {
	url    string
	header map[string]string
	client *http.Client

	// session is the session id a legacy server assigned. It is empty for
	// a modern server, which has no sessions.
	session string

	// version is the protocol version negotiated by the client. The
	// legacy era carries it in a header on requests after the handshake.
	version string

	// tokenSource returns the OAuth bearer token of the server, or "" to
	// send no bearer. It is nil when the server is not authenticated with
	// OAuth. A stored token wins over a static Authorization header.
	tokenSource func(ctx context.Context) (string, error)

	// refreshToken returns a fresh bearer token after the server answered
	// 401, or "" when there is nothing to refresh. It is nil when the
	// transport does not refresh.
	refreshToken func(ctx context.Context) (string, error)

	// handlerMu guards handler, the function called with the method of
	// every notification the server sends on the stream of a request.
	handlerMu sync.Mutex
	handler   func(string)

	mu sync.Mutex
}

// newHTTPTransport returns the transport to an HTTP server.
func newHTTPTransport(server Server) *httpTransport {
	return &httpTransport{
		url:    server.URL,
		header: server.Headers,
		client: &http.Client{Timeout: httpTimeout, CheckRedirect: httpguard.CheckRedirect},
	}
}

// request sends a request and waits for its answer.
func (t *httpTransport) request(ctx context.Context, req *message) (*message, error) {
	resp, err := t.send(ctx, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusAccepted {
		// The server accepted the request without answering it. A
		// notification is answered this way, and a request is not: a
		// request has to carry an answer, and a server that does not
		// send one is a server the client cannot talk to.
		return nil, fmt.Errorf("the MCP server accepted the request without answering it")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("the MCP server answered %s: %s", resp.Status, readSnippet(resp.Body))
	}

	return readResponse(resp, t.notificationHandler())
}

// send puts a message on the wire and returns the answer of the server.
//
// When the server answers 401 and the transport has a refresh source, the
// token is refreshed and the request is replayed once: the body was built
// as bytes, so the retry sends the same message. A second 401 is returned
// to the caller as it is.
func (t *httpTransport) send(ctx context.Context, req *message) (*http.Response, error) {
	body, err := marshalMessage(req)
	if err != nil {
		return nil, err
	}

	bearer := ""
	if t.tokenSource != nil {
		bearer, err = t.tokenSource(ctx)
		if err != nil {
			return nil, fmt.Errorf("call the MCP server: %w", err)
		}
	}

	for attempt := 0; ; attempt++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("call the MCP server: %w", err)
		}

		t.setHeaders(httpReq, req, bearer)

		resp, err := t.client.Do(httpReq)
		if err != nil {
			return nil, fmt.Errorf("call the MCP server: %w", err)
		}

		// A legacy server assigns a session with the answer of the
		// handshake and expects it on every later request.
		if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
			t.mu.Lock()
			t.session = id
			t.mu.Unlock()
		}

		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && t.refreshToken != nil {
			refreshed, refreshErr := t.refreshToken(ctx)
			if refreshErr != nil {
				_ = resp.Body.Close()
				return nil, fmt.Errorf("call the MCP server: %w", refreshErr)
			}
			if refreshed != "" {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				bearer = refreshed
				continue
			}
		}

		return resp, nil
	}
}

// notify sends a notification.
//
// A notification has no answer: the server accepts it and says so with a
// 202 or a 204, and that is the whole answer.
func (t *httpTransport) notify(ctx context.Context, method string, params map[string]any) error {
	resp, err := t.send(ctx, &message{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("the MCP server answered %s: %s", resp.Status, readSnippet(resp.Body))
	}

	return nil
}

// logs returns the lines the server wrote that were not protocol messages.
//
// A server over HTTP has no standard streams: it has no log channel.
func (t *httpTransport) logs() []string { return nil }

// setProtocolVersion records the version negotiated with the server.
func (t *httpTransport) setProtocolVersion(version string) {
	t.mu.Lock()
	t.version = version
	t.mu.Unlock()
}

// setNotificationHandler installs the function called with the method of
// every notification the server sends.
//
// Only a notification that rides the response stream of a request is seen:
// this client never opens the standalone GET event stream of the protocol,
// so a server push on that stream is not received. The handler runs on the
// goroutine that reads the response, so it must not block.
func (t *httpTransport) setNotificationHandler(fn func(method string)) {
	t.handlerMu.Lock()
	t.handler = fn
	t.handlerMu.Unlock()
}

// notificationHandler returns the handler of the notifications of the
// server, or nil when none is installed.
func (t *httpTransport) notificationHandler() func(string) {
	t.handlerMu.Lock()
	defer t.handlerMu.Unlock()
	return t.handler
}

// close releases the transport.
func (t *httpTransport) close() error {
	t.client.CloseIdleConnections()
	return nil
}

// setHeaders puts the headers of the request on it.
//
// The protocol mirrors the method and the name of the tool into the
// headers, so an intermediary can route the request without reading the
// body, and the headers of the server are added on top. A bearer token from
// the OAuth sign-in wins over a static Authorization header.
func (t *httpTransport) setHeaders(req *http.Request, msg *message, bearer string) {
	for key, value := range t.header {
		req.Header.Set(key, value)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	t.mu.Lock()
	session := t.session
	t.mu.Unlock()

	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}

	// The version of a modern request is in its metadata, and the header
	// that names it is the same version. A legacy request carries no
	// metadata and no version.
	version := requestVersion(msg)
	if version == "" {
		t.mu.Lock()
		version = t.version
		t.mu.Unlock()
	}
	if version != "" {
		req.Header.Set("MCP-Protocol-Version", version)
	}

	if msg.Method != "" {
		req.Header.Set("Mcp-Method", msg.Method)
	}
	if name := paramsName(msg.Params); name != "" {
		req.Header.Set("Mcp-Name", name)
	}
}

// requestVersion returns the protocol version a request declares.
func requestVersion(msg *message) string {
	if msg.Params == nil {
		return ""
	}

	meta, ok := msg.Params["_meta"].(map[string]any)
	if !ok {
		return ""
	}

	version, _ := meta[metaProtocolVersion].(string)
	return version
}

// paramsName returns the name of the tool or of the prompt a request is
// about.
func paramsName(params map[string]any) string {
	if params == nil {
		return ""
	}
	name, _ := params["name"].(string)
	return name
}

// readResponse reads the answer of a server.
//
// The answer is either a JSON object or a stream of server-sent events that
// ends with the answer. A notification that rides the stream is passed to
// handler when it is not nil.
func readResponse(resp *http.Response, handler func(string)) (*message, error) {
	contentType := resp.Header.Get("Content-Type")

	if strings.Contains(contentType, "text/event-stream") {
		return readEventStream(resp.Body, handler)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("read the answer of the MCP server: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("the MCP server answered with an empty body")
	}

	msg, err := parseMessage(data)
	if err != nil {
		return nil, fmt.Errorf("read the answer of the MCP server: %w", err)
	}
	return msg, nil
}

// readEventStream reads the answer of a server that answered with a stream
// of server-sent events.
//
// A notification of the stream is handed to handler when it is not nil,
// and the answer is the message that carries the id of the request.
func readEventStream(body io.Reader, handler func(string)) (*message, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxHTTPBodyBytes)

	dispatch := func(data []string) (*message, error) {
		msg, method, err := parseEventData(data)
		if err != nil {
			return nil, err
		}
		if msg != nil {
			return msg, nil
		}
		if method != "" && handler != nil {
			handler(method)
		}
		return nil, nil
	}

	var data []string

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")

		if line == "" {
			// The end of an event.
			msg, err := dispatch(data)
			if err != nil {
				return nil, err
			}
			if msg != nil {
				return msg, nil
			}
			data = data[:0]
			continue
		}

		if strings.HasPrefix(line, ":") {
			// A comment, a keep-alive. It carries nothing.
			continue
		}

		if after, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(after, " "))
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read the answer of the MCP server: %w", err)
	}

	msg, err := dispatch(data)
	if err != nil {
		return nil, err
	}
	if msg != nil {
		return msg, nil
	}

	return nil, fmt.Errorf("the MCP server ended the event stream without an answer")
}

// parseEventData reads the message of an event.
//
// An event that carries no id is a notification and not the answer of a
// request: it returns no message, and the method of the notification.
func parseEventData(data []string) (*message, string, error) {
	if len(data) == 0 {
		return nil, "", nil
	}

	msg, err := parseMessage([]byte(strings.Join(data, "\n")))
	if err != nil {
		return nil, "", fmt.Errorf("read the answer of the MCP server: %w", err)
	}
	if msg.ID == nil {
		// A notification of the stream, not the answer.
		return nil, msg.Method, nil
	}
	return msg, "", nil
}

// readSnippet reads the beginning of a body, for an error message.
func readSnippet(body io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(body, 2048))
	if err != nil {
		return ""
	}

	text := strings.TrimSpace(string(data))
	if len(text) > 500 {
		text = text[:500] + "…"
	}
	return text
}

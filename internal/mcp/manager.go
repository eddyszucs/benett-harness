package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// startupTimeout is the time a server is given to start and to answer.
//
// A server that does not come in time is reported and skipped: a session
// with one broken server is a session, and a session that waits for a
// server that never comes is not.
const startupTimeout = 30 * time.Second

// Manager holds the MCP servers of a session.
//
// The servers are started when the session needs their tools: the first
// request, or the startup of the session when it was asked to be eager.
// A server that fails to start is reported and skipped, and the tools of
// the other servers are still there.
type Manager struct {
	servers  []Server
	registry *tools.Registry

	// report is called with the server that did not come up. It may be
	// nil, and a session that does not report the failures keeps them
	// for the caller to read.
	report func(error)

	// tokenStore holds the OAuth sign-in of the remote servers. It is nil
	// until the composition root installs it; a server without a stored
	// sign-in then sends no bearer token.
	tokenStore *TokenStore

	// loaded reports whether the tool of a wire name was loaded by the
	// model. It is nil until the composition root installs it; a manager
	// without it treats every tool as not loaded.
	loaded func(wireName string) bool

	// refreshMu serializes the refreshes of the tool lists. A refresh holds
	// it across the round trip that lists the tools, so a later refresh of
	// the same or another server waits for it, up to startupTimeout. That
	// is acceptable: refreshes are rare, and an out-of-order application of
	// two lists would leave the registry with the older one.
	refreshMu sync.Mutex

	mu       sync.Mutex
	started  bool
	sessions []*session
	failures []error

	// startReady is closed when the startup that set started has finished.
	// Concurrent callers of Start wait on it so none of them observes a
	// half-started manager. It is created in NewManager and lazily for a
	// zero-value Manager.
	startReady chan struct{}

	// refreshActive marks the servers whose tool list is being refreshed.
	// It is guarded by mu and lazily initialized.
	refreshActive map[string]bool
}

// session is one server that came up.
type session struct {
	server    Server
	client    *Client
	tools     []tools.Tool
	toolNames map[string]bool
}

// NewManager returns a manager for the servers of a session.
//
// The registry is where the tools of the servers are registered, so the
// model sees them like every other tool. The report function is called
// with every server that did not come up.
func NewManager(servers []Server, registry *tools.Registry, report func(error)) *Manager {
	return &Manager{
		servers:    servers,
		registry:   registry,
		report:     report,
		startReady: make(chan struct{}),
	}
}

// startOutcome is what the start of one server produced.
type startOutcome struct {
	session *session
	err     error
}

// SetReport sets the function that is called with every server that does
// not come up.
//
// It is set after the manager is built, because the writer the report goes
// to belongs to the session and not to the configuration.
func (m *Manager) SetReport(report func(error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.report = report
}

// SetTokenStore installs the store of the OAuth sign-ins of the remote
// servers.
//
// It is set before the servers start, the way SetReport is: a server that
// has a stored sign-in sends its bearer token, and a server with an oauth
// block but no sign-in reports that it has to be authenticated first.
func (m *Manager) SetTokenStore(store *TokenStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokenStore = store
}

// SetLoaded installs the predicate that reports whether the tool of a wire
// name was loaded by the model.
//
// It is set after the manager is built, the way SetReport is: the set of
// loaded tools belongs to the session.
func (m *Manager) SetLoaded(loaded func(wireName string) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loaded = loaded
}

// CatalogBlock returns the catalog of the deferred tools of the servers.
//
// It is empty when there is no registry. A manager without a loaded
// predicate reports every deferred tool as not loaded.
func (m *Manager) CatalogBlock() string {
	m.mu.Lock()
	registry := m.registry
	loaded := m.loaded
	m.mu.Unlock()

	if registry == nil {
		return ""
	}
	if loaded == nil {
		loaded = func(string) bool { return false }
	}
	return tools.DeferredCatalog(registry.List(), loaded)
}

// Start starts the servers that are not started yet.
//
// It is safe to call it again: the servers are started once. The servers
// are started in parallel, and a server that fails does not stop the
// others.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.started {
		ch := m.startReady
		m.mu.Unlock()
		if ch != nil {
			<-ch
		}
		return nil
	}
	m.started = true
	if m.startReady == nil {
		m.startReady = make(chan struct{})
	}
	startReady := m.startReady
	servers := m.servers
	m.mu.Unlock()

	// Every path after started is set reaches this close, and the refresh
	// lock is released before it, so a waiting caller never observes the
	// servers half-started or the startup lock still held.
	defer close(startReady)

	// A notification that arrives while the servers are starting (the
	// handler is installed as soon as each server comes up) launches a
	// refresh on its own goroutine. Hold the refresh lock for the whole
	// startup window so that refresh waits until every tool is registered
	// and every session is appended. Without it, a refresh that finds no
	// session would race with the initial registration. refreshTools does
	// not call Start, so this cannot deadlock.
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	outcomes := make([]startOutcome, len(servers))

	var wg sync.WaitGroup
	for i, server := range servers {
		if server.Disabled {
			continue
		}

		wg.Add(1)
		go func(i int, server Server) {
			defer wg.Done()
			// A third-party server must not be able to take the process
			// down through an unexpected panic. Convert it into the same
			// reported-and-skipped outcome as any other start failure.
			defer func() {
				if recovered := recover(); recovered != nil {
					outcomes[i] = startOutcome{err: fmt.Errorf(
						"the MCP server %q panicked while starting: %v", server.Name, recovered)}
				}
			}()
			outcomes[i] = m.startServer(ctx, server)
		}(i, server)
	}
	wg.Wait()

	// The tools are registered from this goroutine: the registry is not
	// safe for concurrent use, and the servers run on their own
	// goroutines.
	for _, outcome := range outcomes {
		if outcome.err != nil {
			m.fail(outcome.err)
			continue
		}
		if outcome.session == nil {
			continue
		}

		for _, tool := range outcome.session.tools {
			if err := m.registry.Register(tool); err != nil {
				m.fail(fmt.Errorf("the MCP server %q: %w", outcome.session.server.Name, err))
			}
		}

		m.mu.Lock()
		m.sessions = append(m.sessions, outcome.session)
		m.mu.Unlock()
	}

	return nil
}

// fail records a server that did not come up and reports it.
//
// The server is reported to the user as it fails: a server that is broken
// is broken now, and the user is the one who has to know.
func (m *Manager) fail(err error) {
	m.mu.Lock()
	m.failures = append(m.failures, err)
	report := m.report
	m.mu.Unlock()

	if report != nil {
		report(err)
	}
}

// startServer starts one server and reads its tools.
func (m *Manager) startServer(ctx context.Context, server Server) startOutcome {
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()

	transport, err := m.transport(server)
	if err != nil {
		return startOutcome{err: fmt.Errorf("the MCP server %q: %w", server.Name, err)}
	}

	client, err := NewClient(ctx, transport)
	if err != nil {
		failure := m.failure(server, transport, err)
		_ = transport.close()
		return startOutcome{err: failure}
	}

	list, err := client.Tools(ctx)
	if err != nil {
		failure := m.failure(server, transport, err)
		_ = transport.close()
		return startOutcome{err: failure}
	}

	exposed := exposeTools(server, client, list)
	toolNames := make(map[string]bool, len(list))
	for _, def := range list {
		toolNames[def.Name] = true
	}

	// A server that reports a change of its tools is listened to. The
	// handler runs on the goroutine that reads the server, so the refresh
	// is set off on its own.
	if ns, ok := transport.(notificationSource); ok {
		sessClient := client
		sessServer := server
		ns.setNotificationHandler(func(method string) {
			if method == methodToolsListChanged {
				m.scheduleRefresh(sessServer, sessClient)
			}
		})
	}

	return startOutcome{session: &session{server: server, client: client, tools: exposed, toolNames: toolNames}}
}

// exposeTools turns the tools of a server into the tools of the harness.
//
// The tools of a server are deferred unless the server is marked AlwaysLoad:
// the model is offered only the tools that were loaded through the search
// of tools.
func exposeTools(server Server, client *Client, list []Tool) []tools.Tool {
	exposed := make([]tools.Tool, 0, len(list))
	for _, def := range list {
		exposed = append(exposed, &tool{
			server:      server.Name,
			def:         def,
			client:      client,
			safeName:    providerToolName(server.Name, def.Name),
			displayName: server.Name + "/" + def.Name,
			deferred:    !server.AlwaysLoad,
		})
	}
	return exposed
}

// scheduleRefresh starts a refresh of one server's tools on its own
// goroutine unless a refresh of that server is already in flight.
//
// A notification that arrives while a refresh of the same server is running
// is dropped. Dropping instead of queueing breaks the notification loop a
// server would otherwise cause when its tools/list response re-triggers
// notifications/tools/list_changed: the refresh in flight already carries
// the current list, and another refresh of it would notify again.
func (m *Manager) scheduleRefresh(server Server, client *Client) {
	m.mu.Lock()
	if m.refreshActive[server.Name] {
		m.mu.Unlock()
		return
	}
	if m.refreshActive == nil {
		m.refreshActive = make(map[string]bool)
	}
	m.refreshActive[server.Name] = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.refreshActive, server.Name)
			m.mu.Unlock()
		}()
		m.refreshTools(server, client)
	}()
}

// refreshTools re-lists one server's tools after notifications/tools/list_changed
// and swaps them in the registry. Failures are reported like start failures.
func (m *Manager) refreshTools(server Server, client *Client) {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
	defer cancel()

	defs, err := client.Tools(ctx)
	if err != nil {
		m.fail(fmt.Errorf("refresh the tools of the MCP server %q: %w", server.Name, err))
		return
	}

	newTools := exposeTools(server, client, defs)

	toolNames := make(map[string]bool, len(defs))
	for _, def := range defs {
		toolNames[def.Name] = true
	}

	m.mu.Lock()
	var current *session
	for _, s := range m.sessions {
		if s.server.Name == server.Name {
			current = s
			break
		}
	}
	var oldNames []string
	if current != nil {
		oldNames = make([]string, 0, len(current.tools))
		for _, t := range current.tools {
			oldNames = append(oldNames, t.Name())
		}
	}
	serverNames := make([]string, 0, len(m.servers))
	for _, s := range m.servers {
		serverNames = append(serverNames, s.Name)
	}
	m.mu.Unlock()

	if current == nil && m.registry != nil {
		// A list_changed that arrives before Start appends the session
		// finds no session to name the old tools. The registry already
		// holds them from the start, and without their names Replace
		// skips the new tools as collisions with a non-old name and the
		// stale set stays. They are derived from the registry itself, and
		// only the ones this server owns: a tool of a longer configured
		// server name that shares the prefix (a plugin server inside a
		// plugin) belongs to that server.
		for _, t := range m.registry.List() {
			if displayOwnedBy(tools.DisplayName(t), server.Name, serverNames) {
				oldNames = append(oldNames, t.Name())
			}
		}
	}

	// The registry and the session are updated under one lock hold: a
	// caller that reads the tools of the session never sees the new
	// session list beside the old registry tools or the reverse. Lock
	// order is mu -> registry.mu, and no path takes them in reverse.
	m.mu.Lock()
	if m.registry != nil {
		m.registry.Replace(oldNames, newTools)
	}
	if current != nil {
		current.tools = newTools
		current.toolNames = toolNames
	}
	m.mu.Unlock()
}

// CallTool calls a tool of a server by its "server/tool" name.
//
// It starts the servers when they are not started yet, the way the loop
// prepares the tools before a request. The bool says that the server
// reported the tool result as an error; an error says that the call could
// not be made.
func (m *Manager) CallTool(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	target, toolName, _, err := m.callTarget(ctx, name)
	if err != nil {
		return "", false, err
	}
	return target.client.callTool(ctx, toolName, args)
}

// CallReadOnlyTool is CallTool for the hook handlers: a hook MCP call
// has no approval boundary of its own — nothing asks the user about it
// — so only a tool the server annotated read-only (readOnlyHint) may
// run through it. Any other tool is refused before the server is asked.
// The hint gates this path only; it never classifies a tool for the
// permission layer (internal/permission keeps MCP tools fail-closed).
func (m *Manager) CallReadOnlyTool(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	target, toolName, exposed, err := m.callTarget(ctx, name)
	if err != nil {
		return "", false, err
	}
	readOnly := false
	for _, candidate := range exposed {
		if named, ok := candidate.(*tool); ok && named.def.Name == toolName && named.def.Annotations.ReadOnlyHint {
			readOnly = true
			break
		}
	}
	if !readOnly {
		return "", false, fmt.Errorf("the MCP tool %q is not annotated read-only: a hook handler may only call read-only tools", name)
	}
	return target.client.callTool(ctx, toolName, args)
}

// callTarget resolves a "server/tool" name to its running session and
// tool, starting the servers first, and returns the exposed tools of
// the session under the same lock hold.
func (m *Manager) callTarget(ctx context.Context, name string) (*session, string, []tools.Tool, error) {
	if !strings.Contains(name, "/") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return nil, "", nil, fmt.Errorf("the MCP tool %q is not named server/tool", name)
	}
	if err := m.Start(ctx); err != nil {
		return nil, "", nil, err
	}

	m.mu.Lock()
	target, toolName := resolveTool(m.sessions, name)
	hasTool := target != nil && target.toolNames[toolName]
	var exposed []tools.Tool
	if target != nil {
		exposed = target.tools
	}
	m.mu.Unlock()

	if target == nil {
		serverName, _, _ := strings.Cut(name, "/")
		for _, configured := range m.servers {
			if strings.HasPrefix(name, configured.Name+"/") && len(configured.Name) > len(serverName) {
				serverName = configured.Name
			}
		}
		return nil, "", nil, fmt.Errorf("the MCP server %q is not running", serverName)
	}
	if !hasTool {
		return nil, "", nil, fmt.Errorf("the MCP server %q has no tool %q", target.server.Name, toolName)
	}
	return target, toolName, exposed, nil
}

// resolveTool finds the running server and the tool of a "server/tool" name.
//
// A plugin server is named "<plugin>/<server>", so its tools are called
// "<plugin>/<server>/<tool>": the longest server name whose "<name>/" prefix
// matches the call wins, and the rest is the tool. Without a matching
// server it returns nil.
func resolveTool(sessions []*session, name string) (*session, string) {
	var target *session
	toolName := ""
	for _, s := range sessions {
		prefix := s.server.Name + "/"
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		candidate := strings.TrimPrefix(name, prefix)
		if candidate == "" {
			continue
		}
		if target == nil || len(s.server.Name) > len(target.server.Name) {
			target = s
			toolName = candidate
		}
	}
	if target == nil {
		return nil, ""
	}
	return target, toolName
}

// displayOwnedBy reports whether a display name "server/tool" belongs to
// server among the configured server names.
//
// A plugin server is named "<plugin>/<server>", so "plugin/demo/tool" starts
// with both "plugin/" and "plugin/demo/". The longest candidate that prefixes
// the display name owns the tool; a shorter server may not collect it.
func displayOwnedBy(display, server string, names []string) bool {
	if !strings.HasPrefix(display, server+"/") {
		return false
	}
	for _, name := range names {
		if name == server || len(name) <= len(server) {
			continue
		}
		if strings.HasPrefix(display, name+"/") {
			return false
		}
	}
	return true
}

// failure returns the error of a server that did not come up.
//
// The log of the server is part of the error: a server that wrote why it
// stopped is the difference between a report the user can act on and one
// they cannot.
func (m *Manager) failure(server Server, transport transport, err error) error {
	failure := fmt.Errorf("the MCP server %q: %w", server.Name, err)

	logs := transport.logs()
	if len(logs) == 0 {
		return failure
	}

	tail := logs
	if len(tail) > 10 {
		tail = tail[len(tail)-10:]
	}
	return fmt.Errorf("%w\n%s", failure, strings.Join(tail, "\n"))
}

// transport returns the transport of a server.
//
// An HTTP server with a token store gets the OAuth token sources: the
// bearer token of its stored sign-in, refreshed before it expires, and a
// refresh after a 401. A server without a stored sign-in and without an
// oauth block sends exactly what it sent before.
func (m *Manager) transport(server Server) (transport, error) {
	if server.Stdio() {
		return newStdioTransport(server)
	}
	t := newHTTPTransport(server)

	m.mu.Lock()
	store := m.tokenStore
	m.mu.Unlock()
	if store != nil {
		t.tokenSource = tokenSource(store, server)
		t.refreshToken = refreshTokenSource(store, server)
	}
	return t, nil
}

// tokenRefreshWindow is how long before its expiry an access token is
// refreshed while it is still valid.
const tokenRefreshWindow = 60 * time.Second

// staticAuthorization reports whether the server carries a static
// Authorization header of its own.
func staticAuthorization(server Server) bool {
	for key := range server.Headers {
		if strings.EqualFold(key, "Authorization") {
			return true
		}
	}
	return false
}

// notAuthenticatedError is the hint of a remote server that wants a sign-in.
func notAuthenticatedError(server Server) error {
	return fmt.Errorf("the MCP server %q is not authenticated: run benett mcp auth %s", server.Name, server.Name)
}

// tokenSource returns the bearer token of a stored sign-in for one server.
//
// A server without a stored sign-in sends no bearer token; when the server
// declares an oauth block and has no static Authorization header to fall
// back on, the error tells the user to authenticate. A stored token issued
// for another server URL, or before tokens were bound to a URL, is refused
// with the sign-in command instead of being sent. A token that is about to
// expire is refreshed first.
func tokenSource(store *TokenStore, server Server) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		ts, err := store.Load(server.Name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if server.OAuth != nil && !staticAuthorization(server) {
					return "", notAuthenticatedError(server)
				}
				return "", nil
			}
			return "", err
		}
		if ts.ServerURL == "" || ts.ServerURL != server.URL {
			return "", tokenServerError(server, ts)
		}
		if ts.AccessToken == "" {
			if server.OAuth != nil && !staticAuthorization(server) {
				return "", notAuthenticatedError(server)
			}
			return "", nil
		}
		if !ts.ExpiresAt.IsZero() && time.Until(ts.ExpiresAt) < tokenRefreshWindow {
			if ts.RefreshToken == "" {
				return "", fmt.Errorf("the sign-in of the MCP server %q expired: run benett mcp auth %s", server.Name, server.Name)
			}
			refreshed, err := Refresh(ctx, store, server, ts)
			if err != nil {
				return "", fmt.Errorf("refresh the sign-in of the MCP server %q: %w", server.Name, err)
			}
			ts = refreshed
		}
		return ts.AccessToken, nil
	}
}

// refreshTokenSource returns a fresh bearer token after a 401.
//
// It returns "" and no error when the server has no stored sign-in and no
// oauth block: a plain HTTP server with a static header or no header keeps
// the 401 it answered. A token issued for another server URL (or unbound)
// is refused instead of refreshed.
func refreshTokenSource(store *TokenStore, server Server) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		ts, err := store.Load(server.Name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if server.OAuth != nil && !staticAuthorization(server) {
					return "", notAuthenticatedError(server)
				}
				return "", nil
			}
			return "", err
		}
		if ts.ServerURL == "" || ts.ServerURL != server.URL {
			return "", tokenServerError(server, ts)
		}
		if ts.RefreshToken == "" {
			if server.OAuth == nil {
				return "", nil
			}
			return "", fmt.Errorf("the MCP server %q rejected the token and the sign-in has no refresh token: run benett mcp auth %s", server.Name, server.Name)
		}
		refreshed, err := Refresh(ctx, store, server, ts)
		if err != nil {
			return "", fmt.Errorf("refresh the sign-in of the MCP server %q: %w", server.Name, err)
		}
		return refreshed.AccessToken, nil
	}
}

// Failures returns the servers that did not come up.
//
// A server that did not come up is a server the user believes in and the
// model cannot call, so it is reported.
func (m *Manager) Failures() []error {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]error, len(m.failures))
	copy(out, m.failures)
	return out
}

// Sessions returns the servers that came up.
func (m *Manager) Sessions() []Session {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		deferred, eager := 0, 0
		for _, t := range s.tools {
			if tools.IsDeferred(t) {
				deferred++
			} else {
				eager++
			}
		}
		out = append(out, Session{
			Name:          s.server.Name,
			Version:       s.client.Version(),
			Server:        s.client.Info().Name,
			ServerVersion: s.client.Info().Version,
			Tools:         len(s.tools),
			DeferredTools: deferred,
			EagerTools:    eager,
			Instructions:  s.client.Instructions(),
		})
	}
	return out
}

// Close stops the servers.
func (m *Manager) Close() error {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = nil
	m.mu.Unlock()

	var first error
	for _, s := range sessions {
		if err := s.client.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Session is what the user is told about a server that came up.
type Session struct {
	// Name is the name of the server in the configuration.
	Name string

	// Version is the protocol version the session speaks with it.
	Version string

	// Server is the name the server gave for itself.
	Server string

	// ServerVersion is the version the server gave for itself.
	ServerVersion string

	// Tools is the number of tools the server exposes.
	Tools int

	// DeferredTools is the number of tools of the server that are kept
	// out of the prompt until they are loaded through the search of tools.
	DeferredTools int

	// EagerTools is the number of tools of the server that are offered to
	// the model eagerly.
	EagerTools int

	// Instructions is the guidance the server gave for the model.
	Instructions string
}

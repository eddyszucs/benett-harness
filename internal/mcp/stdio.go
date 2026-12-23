package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/shell"
)

// The limits of the stdio transport.
const (
	// maxLogLines is the number of lines the log channel of a server
	// keeps.
	maxLogLines = 100

	// maxMessageBytes is the size of the largest line the transport
	// reads. A tool result of a server may be large, and a line that does
	// not fit is a broken server.
	maxMessageBytes = 8 * 1024 * 1024

	// shutdownGrace is the time the server is given to exit after its
	// input was closed.
	shutdownGrace = 2 * time.Second
)

// stdioTransport speaks to a server that runs as a subprocess.
//
// The messages are newline-delimited JSON on the standard streams of the
// process: one JSON-RPC message per line, no embedded newline. Whatever
// the server writes that is not a message is its log, and the log is kept
// and shown, not parsed.
type stdioTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser

	writeMu sync.Mutex

	waiters *pending
	logBuf  *logBuffer

	// handlerMu guards handler, the function called with the method of
	// every notification the server sends.
	handlerMu sync.Mutex
	handler   func(string)

	closeOnce sync.Once
	done      chan struct{}
}

// newStdioTransport starts a server and returns the transport to it.
func newStdioTransport(server Server) (*stdioTransport, error) {
	cmd := serverCommand(server)
	shell.Configure(cmd)
	cmd.Env = serverEnv(server)
	// A server started lazily must not inherit the directory the process
	// happens to be in when the model first calls it: the session names
	// the working directory of its servers.
	if server.Dir != "" {
		cmd.Dir = server.Dir
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("start the server: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start the server: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("start the server: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the server: %w", err)
	}

	t := &stdioTransport{
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		waiters: newPending(),
		logBuf:  newLogBuffer(maxLogLines),
		done:    make(chan struct{}),
	}

	go t.readStdout()
	go t.readStderr(stderr)

	return t, nil
}

// request sends a request and waits for its answer.
func (t *stdioTransport) request(ctx context.Context, req *message) (*message, error) {
	ch, err := t.waiters.wait(idKey(req.ID))
	if err != nil {
		return nil, err
	}

	if err := t.write(req); err != nil {
		return nil, err
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return nil, t.failure()
		}
		return msg, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// notify sends a notification.
func (t *stdioTransport) notify(ctx context.Context, method string, params map[string]any) error {
	return t.write(&message{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

// logs returns the lines the server wrote that were not messages.
func (t *stdioTransport) logs() []string {
	return t.logBuf.lines()
}

// setProtocolVersion is meaningful only to the HTTP transport: stdio has no
// protocol-version header.
func (t *stdioTransport) setProtocolVersion(string) {}

// setNotificationHandler installs the function called with the method of
// every notification the server sends.
//
// The handler runs on the goroutine that reads the output of the server, so
// it must not block.
func (t *stdioTransport) setNotificationHandler(fn func(method string)) {
	t.handlerMu.Lock()
	t.handler = fn
	t.handlerMu.Unlock()
}

// notificationHandler returns the handler of the notifications of the
// server, or nil when none is installed.
func (t *stdioTransport) notificationHandler() func(string) {
	t.handlerMu.Lock()
	defer t.handlerMu.Unlock()
	return t.handler
}

// close stops the server.
func (t *stdioTransport) close() error {
	var err error

	t.closeOnce.Do(func() {
		close(t.done)

		// Closing the input is the graceful shutdown signal: the server
		// is expected to exit when its input is closed.
		_ = t.stdin.Close()

		waited := make(chan error, 1)
		go func() { waited <- t.cmd.Wait() }()

		select {
		case err = <-waited:
		case <-time.After(shutdownGrace):
			// The server did not go. It is killed: a server that
			// ignores the end of its input would keep the session
			// alive forever.
			shell.Kill(t.cmd)
			err = <-waited
		}

		t.waiters.fail(errTransportClosed)
	})

	return err
}

// failure returns the error that closed the connection.
func (t *stdioTransport) failure() error {
	return errTransportClosed
}

// write sends one message to the server.
func (t *stdioTransport) write(msg *message) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	select {
	case <-t.done:
		return errTransportClosed
	default:
	}

	if err := writeMessage(t.stdin, msg); err != nil {
		return err
	}
	return nil
}

// readStdout reads the messages of the server, and its log.
func (t *stdioTransport) readStdout() {
	scanner := bufio.NewScanner(t.stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), maxMessageBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		msg, err := parseMessage([]byte(line))
		if err != nil {
			// The server wrote something that is not a message. It
			// is its log, and the log is kept and shown.
			t.logBuf.add(line)
			continue
		}

		if msg.Method != "" && msg.ID == nil {
			// A notification from the server. The handler must not
			// block: it runs on the goroutine that reads the output
			// of the server.
			if h := t.notificationHandler(); h != nil {
				h(msg.Method)
			}
			continue
		}

		t.waiters.deliver(msg)
	}

	if err := scanner.Err(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.logBuf.add("the server stopped: " + err.Error())
	}
	t.waiters.fail(errTransportClosed)
}

// readStderr reads the log of the server.
func (t *stdioTransport) readStderr(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxMessageBytes)

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		t.logBuf.add(line)
	}
}

// serverEnv returns the environment of a stdio server.
//
// The environment of the harness is not inherited: only the variables on
// the list are passed on, and the variables whose name says that they
// carry a credential are dropped even when they are on the list. A server
// that needs a variable names it in the env block of its own file.
//
// The rationale is the same as the one of the permission rules: a server
// is a third party, and a third party does not read the credential of the
// user. Without this, a server without an env block would inherit the
// whole environment of the harness, the API key included.
func serverEnv(server Server) []string {
	env := make([]string, 0, len(serverEnvNames)+len(server.Env))

	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}

		upper := strings.ToUpper(name)
		if isCredentialName(upper) {
			continue
		}
		if !slices.Contains(serverEnvNames, upper) {
			continue
		}

		env = append(env, name+"="+value)
	}

	// The variables of the server come last, so a server may name a
	// variable that is on the list and give it another value.
	names := make([]string, 0, len(server.Env))
	for name := range server.Env {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		env = append(env, name+"="+server.Env[name])
	}

	return env
}

// serverEnvNames are the environment variables a stdio server may see.
//
// The list is short on purpose: a server is a third party, and a third
// party does not read the credential of the user. A server that needs a
// variable of the harness names it in the env block of its own file.
var serverEnvNames = []string{
	"PATH",
	"HOME",
	"USERPROFILE",
	"TMPDIR",
	"TEMP",
	"TMP",
	"SYSTEMROOT",
	"WINDIR",
	"COMSPEC",
	"PATHEXT",
	"SHELL",
	"LANG",
	"LC_ALL",
	"TERM",
}

// credentialSuffixes are the endings of the names of the variables that
// carry a credential.
//
// The rule is on the name and not on the value: the harness cannot know
// what a value holds, but a name that says "key" or "token" is a
// credential everywhere.
var credentialSuffixes = []string{
	"_API_KEY",
	"_TOKEN",
	"_SECRET",
	"_PASSWORD",
	"_PASSWD",
	"_CREDENTIALS",
	"_CREDENTIAL",
}

// credentialNames are the names that carry a credential without an ending
// that names them.
var credentialNames = map[string]bool{
	"API_KEY":               true,
	"TOKEN":                 true,
	"SECRET":                true,
	"PASSWORD":              true,
	"AWS_SECRET_ACCESS_KEY": true,
	"AWS_SESSION_TOKEN":     true,
}

// isCredentialName reports whether the name of a variable says that it
// carries a credential.
func isCredentialName(name string) bool {
	if credentialNames[name] {
		return true
	}
	for _, suffix := range credentialSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// marshalMessage encodes a JSON-RPC message.
func marshalMessage(msg *message) ([]byte, error) {
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("encode the MCP message: %w", err)
	}
	return data, nil
}

// parseMessage decodes a JSON-RPC message.
func parseMessage(data []byte) (*message, error) {
	var msg message
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, fmt.Errorf("decode the MCP message: %w", err)
	}
	return &msg, nil
}

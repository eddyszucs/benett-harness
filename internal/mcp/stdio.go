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
	"strings"
	"sync"
	"time"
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

	closeOnce sync.Once
	done      chan struct{}
}

// newStdioTransport starts a server and returns the transport to it.
func newStdioTransport(server Server) (*stdioTransport, error) {
	cmd := serverCommand(server)
	cmd.Env = serverEnv(server)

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
			if t.cmd.Process != nil {
				_ = t.cmd.Process.Kill()
			}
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
			// A notification from the server. The harness does not
			// use them yet.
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
// The variables of the server are added to the environment of the harness
// and not a replacement of it: a server that needs the PATH of the user
// needs the PATH of the user.
func serverEnv(server Server) []string {
	if len(server.Env) == 0 {
		return nil
	}

	env := os.Environ()
	for key, value := range server.Env {
		env = append(env, key+"="+value)
	}
	return env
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

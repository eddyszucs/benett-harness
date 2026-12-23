package mcp

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// transport is the channel to one MCP server.
//
// The two transports of the protocol are different shapes — a stream of
// messages and a request per HTTP POST — so the client only sees the two
// operations it needs: a request that waits for its answer, and a
// notification that expects none.
type transport interface {
	// request sends a request and waits for the response that carries
	// the same id.
	request(ctx context.Context, req *message) (*message, error)

	// notify sends a notification. The server answers nothing.
	notify(ctx context.Context, method string, params map[string]any) error

	// logs returns the lines the server wrote that were not protocol
	// messages.
	logs() []string

	// setProtocolVersion records the version negotiated with the server.
	// The HTTP transport sends it with legacy requests after the handshake.
	setProtocolVersion(version string)

	// close releases the transport.
	close() error
}

// notificationSource is implemented by transports that can surface server
// notifications. manager uses it when present; transports without it simply
// never report list_changed.
type notificationSource interface {
	setNotificationHandler(fn func(method string))
}

// errTransportClosed is returned when the transport is used after it was
// closed.
var errTransportClosed = errors.New("the MCP connection is closed")

// logBuffer keeps the last lines a server wrote.
//
// The buffer is bounded: a server that talks a lot must not fill the
// memory of the session, and the lines that matter are the last ones.
type logBuffer struct {
	mu      sync.Mutex
	entries []string
	limit   int
}

// newLogBuffer returns a buffer that keeps the last limit lines.
func newLogBuffer(limit int) *logBuffer {
	return &logBuffer{limit: limit}
}

// add records a line.
func (b *logBuffer) add(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(line) == 0 {
		return
	}

	b.entries = append(b.entries, line)
	if len(b.entries) > b.limit {
		b.entries = b.entries[len(b.entries)-b.limit:]
	}
}

// lines returns the lines the buffer holds.
func (b *logBuffer) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make([]string, len(b.entries))
	copy(out, b.entries)
	return out
}

// pending holds the requests that are waiting for their answer.
type pending struct {
	mu      sync.Mutex
	waiters map[string]chan *message
	failure error
	closed  bool
}

// newPending returns an empty set of waiters.
func newPending() *pending {
	return &pending{waiters: map[string]chan *message{}}
}

// wait registers a waiter for an id and returns its channel.
func (p *pending) wait(id string) (<-chan *message, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil, p.failure
	}

	ch := make(chan *message, 1)
	p.waiters[id] = ch
	return ch, nil
}

// deliver hands a message to the waiter of its id.
//
// A message that nobody waits for is dropped: the server answered a
// request that was canceled.
func (p *pending) deliver(msg *message) {
	p.mu.Lock()
	defer p.mu.Unlock()

	ch, ok := p.waiters[idKey(msg.ID)]
	if !ok {
		return
	}
	delete(p.waiters, idKey(msg.ID))

	select {
	case ch <- msg:
	default:
	}
}

// fail closes every waiter with an error.
//
// It is called when the connection breaks: a request that waits for an
// answer that will never come must not wait forever.
func (p *pending) fail(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return
	}
	p.closed = true
	p.failure = err

	for id, ch := range p.waiters {
		close(ch)
		delete(p.waiters, id)
	}
}

// writeMessage writes one JSON-RPC message as a line.
func writeMessage(w interface{ Write([]byte) (int, error) }, msg *message) error {
	data, err := marshalMessage(msg)
	if err != nil {
		return err
	}

	if _, err := w.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write the MCP message: %w", err)
	}
	return nil
}

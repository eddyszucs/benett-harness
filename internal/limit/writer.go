// Package limit provides bounded writers for child-process output.
//
// A command, a hook or a server must never be able to grow the harness's
// memory without bound. The writer keeps a prefix of the output, drains the
// rest so the child does not block, and records how many bytes were dropped.
package limit

import "sync"

// Writer is a concurrency-safe writer that keeps at most Limit bytes.
type Writer struct {
	mu      sync.Mutex
	limit   int
	buf     []byte
	dropped int
}

// NewWriter returns a writer with a byte limit. A non-positive limit keeps
// nothing.
func NewWriter(limit int) *Writer {
	if limit < 0 {
		limit = 0
	}
	return &Writer{limit: limit}
}

// Write implements io.Writer. It always reports a successful write of the
// whole chunk so the child is never stopped by a full buffer.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	remaining := w.limit - len(w.buf)
	if remaining > 0 {
		take := len(p)
		if take > remaining {
			take = remaining
		}
		w.buf = append(w.buf, p[:take]...)
	}
	if len(p) > remaining {
		w.dropped += len(p) - max(remaining, 0)
	}
	return len(p), nil
}

// String returns the retained prefix.
func (w *Writer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf)
}

// Dropped returns the number of bytes that did not fit.
func (w *Writer) Dropped() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dropped
}

// Len returns the number of retained bytes.
func (w *Writer) Len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.buf)
}

// Streaming output for the shell tool.
//
// The shell tool hands output to the rest of the harness through an output
// sink carried on the context. The sink is presentation only: the tool still
// returns the same bounded result, and a context without a sink behaves
// exactly as before.

package tools

import (
	"bytes"
	"context"
	"sync"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/limit"
)

// maxStreamChunk is the largest text one sink event carries. A long line is
// split across events so a single call never hands the renderer a huge
// string.
const maxStreamChunk = 4 * 1024

// OutputSink receives the output of a command while it runs. Each call
// carries at most maxStreamChunk bytes, normally a complete line.
type OutputSink func(text string)

type outputSinkKey struct{}

// WithOutputSink returns a context carrying sink for tools that stream output
// as it is produced. A nil sink leaves ctx unchanged.
func WithOutputSink(ctx context.Context, sink OutputSink) context.Context {
	if sink == nil {
		return ctx
	}
	return context.WithValue(ctx, outputSinkKey{}, sink)
}

// OutputSinkFrom returns the output sink carried by ctx, or nil when there is
// none.
func OutputSinkFrom(ctx context.Context) OutputSink {
	if ctx == nil {
		return nil
	}
	sink, _ := ctx.Value(outputSinkKey{}).(OutputSink)
	return sink
}

// streamWriter buffers command output and forwards complete lines to a sink
// as they arrive. A partial line stays buffered until its newline arrives or
// Flush is called. It is safe for concurrent use because stdout and stderr
// may write at once.
type streamWriter struct {
	mu      sync.Mutex
	sink    OutputSink
	buf     []byte
	stopped bool
}

// newStreamWriter returns a writer forwarding lines to sink.
func newStreamWriter(sink OutputSink) *streamWriter {
	return &streamWriter{sink: sink}
}

// Write implements io.Writer. It always reports the whole chunk written so
// the child is never stopped by a full buffer.
func (w *streamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stopped {
		// Promoted to a background job: the output belongs to
		// shell_output now, and must not keep streaming into the
		// conversation for the life of the process.
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	for len(w.buf) > 0 {
		if i := bytes.IndexByte(w.buf, '\n'); i >= 0 {
			w.emitLocked(w.buf[:i+1])
			w.buf = w.buf[i+1:]
			continue
		}
		if len(w.buf) <= maxStreamChunk {
			break
		}
		// A line without a newline must not grow the buffer without
		// bound: hand the renderer the first chunk now.
		cut := streamCut(w.buf)
		w.emitLocked(w.buf[:cut])
		w.buf = w.buf[cut:]
	}
	return len(p), nil
}

// Stop ends the stream: buffered output is dropped and later writes are
// accepted and discarded. Safe on a nil writer.
func (w *streamWriter) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = true
	w.buf = nil
}

// Flush emits whatever partial line is still buffered. It is safe to call on
// a nil writer and safe to call more than once.
func (w *streamWriter) Flush() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) == 0 {
		return
	}
	w.emitLocked(w.buf)
	w.buf = nil
}

// emitLocked forwards text to the sink in chunks of at most maxStreamChunk
// bytes. The caller holds w.mu, which keeps the sink calls in order.
func (w *streamWriter) emitLocked(text []byte) {
	for len(text) > 0 {
		cut := streamCut(text)
		if cut < len(text) {
			if piece := limit.Prefix(string(text), cut); piece != "" {
				w.sink(piece)
			}
		} else {
			w.sink(string(text))
		}
		text = text[cut:]
	}
}

// streamCut returns the length of the next chunk of text: at most
// maxStreamChunk bytes, backed off to a rune boundary when the cut would
// split a multi-byte rune.
func streamCut(text []byte) int {
	if len(text) <= maxStreamChunk {
		return len(text)
	}
	cut := maxStreamChunk
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	if cut == 0 {
		return maxStreamChunk
	}
	return cut
}

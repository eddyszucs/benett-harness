package app

// Print mode: the non-interactive run over a built session and
// the sink that renders its events as text or JSON lines.

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// runPrint runs one task non-interactively and writes the answer to stdout.
//
// When agent is not empty the task is the brief of that subagent: the main
// model is not called and the result of the subagent is the answer.
func runPrint(ctx context.Context, stdout, stderr io.Writer, sess *Session, task, agent string, quiet ...bool) error {
	quietOutput := len(quiet) > 0 && quiet[0]
	sink := &printSink{out: stdout, notes: stderr, quiet: quietOutput}
	sess.Loop.SetSink(sink)

	// The id of the session goes to stderr: stdout carries the answer of
	// the model, and a script that reads it should not have to strip a
	// header off it.
	fmt.Fprintf(stderr, "session %s\n", sess.SessionID)

	if agent != "" {
		result, err := sess.Loop.RunAgent(ctx, agent, task)
		if err != nil {
			return err
		}
		// The text of a child is not streamed to the session sink, so the
		// result is printed here when the subagent returned one.
		sink.writeFinal(result)
		return nil
	}

	resp, err := sess.Loop.Run(ctx, task)
	if err != nil {
		return err
	}

	// The sink already streamed the text as it arrived. Only a provider
	// that produced nothing printable needs the final answer here.
	sink.writeFinal(resp.Text())
	return nil
}

// runPrintJSON runs one task non-interactively and writes its events to
// stdout as JSON lines.
//
// The session identifier still goes to stderr, as in text mode, and stdout
// carries only the event stream. A run that fails ends its stream with an
// error event and still returns the error; a run that succeeds ends it
// with run_finished, and nothing follows either terminator.
//
// When agent is not empty the task is the brief of that subagent and the
// stream carries its life as the subagent events, followed by the text of
// its result.
func runPrintJSON(ctx context.Context, stdout, stderr io.Writer, sess *Session, task, agent string, quiet bool) error {
	sink := newJSONSink(stdout, sess.SessionID, quiet)
	// cost_usd prices each step with the model in effect at the moment the
	// step closes, from the session configuration; an unpriced model or an
	// unmeasured usage emits null.
	sink.costFn = func(usage provider.Usage) (float64, bool) {
		return cli.CostForCallUsage(sess.Config, sess.Loop.RequestModel(), usage)
	}
	sess.Loop.SetSink(sink)
	sink.Session()

	fmt.Fprintf(stderr, "session %s\n", sess.SessionID)

	if agent != "" {
		result, err := sess.Loop.RunAgent(ctx, agent, task)
		if err != nil {
			// A background agent outlives the turn that spawned it: it
			// is stopped before the terminator, so nothing follows it.
			sess.Loop.CloseAgents()
			sink.Failure(err)
			return err
		}
		if result != "" {
			sink.TextDelta(result)
		}
		sess.Loop.CloseAgents()
		sink.RunFinished()
		return nil
	}

	resp, err := sess.Loop.Run(ctx, task)
	if err != nil {
		// A background agent outlives the turn that spawned it: it is
		// stopped and waited for before the terminator, so nothing is
		// emitted after it.
		sess.Loop.CloseAgents()
		sink.Failure(err)
		return err
	}

	// A command of the session (/factory, /btw) or a provider that
	// streams nothing returns its text without a stream event. The step
	// stays open because no usage closed it: run_finished terminates the
	// stream after the text event.
	if !sink.SawText() && resp.Text() != "" {
		sink.TextDelta(resp.Text())
	}
	sess.Loop.CloseAgents()
	sink.RunFinished()
	return nil
}

// printSink writes the assistant text to a writer as it streams.
type printSink struct {
	out io.Writer

	// notes is where the remarks of the session go. They are not part of
	// the answer of the model, so they do not go to the same writer.
	notes io.Writer

	// mu serializes the writes and wrote: a background agent reports to
	// the sink on a goroutine of its own while the turn is writing.
	mu sync.Mutex

	// wrote records that something was written, so the final response
	// is not printed a second time.
	wrote bool

	// quiet keeps tool results out of stdout for scripts that want the
	// answer alone.
	quiet bool
}

// TextDelta implements provider.EventSink.
func (s *printSink) TextDelta(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
	fmt.Fprint(s.out, text)
}

// writeFinal prints the fallback answer when nothing was written yet.
//
// The check and the write happen under the lock of the sink, so a
// background agent cannot interleave a line between them.
func (s *printSink) writeFinal(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote {
		return
	}
	s.wrote = true
	fmt.Fprintln(s.out, text)
}

// ToolCallStarted implements provider.EventSink.
func (s *printSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *printSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *printSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *printSink) ToolResult(id, name, output string, isError bool) {
	if s.quiet {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
	if isError {
		fmt.Fprintf(s.out, "\n[%s failed] %s\n", name, output)
		return
	}
	fmt.Fprintf(s.out, "\n[%s] %s\n", name, output)
}

// TokenUsage implements provider.EventSink.
func (s *printSink) TokenUsage(provider.Usage) {}

// Notice implements agent.NoticeSink.
//
// A remark of the session is reported, so the log of a headless run says
// what the harness did and why. The prefix is the harness and not a hook:
// a remark is not always about a hook.
//
// The remark goes to the error output: stdout carries the answer of the
// model, and a remark is not part of it.
func (s *printSink) Notice(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.notes
	if out == nil {
		out = s.out
	}
	fmt.Fprintf(out, "\n[benett] %s\n", text)
}

// SubagentStarted implements agent.SubagentSink.
//
// A running subagent is reported, so the log of a headless run says that
// one ran and which one it was.
func (s *printSink) SubagentStarted(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "\n[subagent %s] running\n", name)
}

// SubagentActivity implements agent.SubagentSink.
func (s *printSink) SubagentActivity(name, activity string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] %s\n", name, activity)
}

// SubagentFinished implements agent.SubagentSink.
func (s *printSink) SubagentFinished(name string, usage provider.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] finished: %d tokens in, %d tokens out\n",
		name, usage.TotalInputTokens(), usage.OutputTokens)
}

// SubagentFailed implements agent.SubagentSink.
func (s *printSink) SubagentFailed(name string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] failed: %v\n", name, err)
}

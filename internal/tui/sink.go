// The event sink turns the events of a run into messages of the Bubble Tea
// event loop.

package tui

import (
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// The messages the event sink turns the events of a run into.
type (
	// textDeltaMsg carries a fragment of the answer of the model.
	textDeltaMsg struct{ text string }

	// thinkingMsg carries one reasoning block of the model.
	thinkingMsg struct{ text string }

	// toolCallStartedMsg reports a tool call the model began.
	toolCallStartedMsg struct {
		id   string
		name string
	}

	// toolCallDeltaMsg carries a fragment of the arguments of a tool call.
	toolCallDeltaMsg struct {
		id       string
		fragment string
	}

	// toolCallCompletedMsg reports the finished arguments of a tool call.
	toolCallCompletedMsg struct {
		id   string
		name string
		args map[string]any
	}

	// toolResultMsg reports the outcome of a tool call.
	toolResultMsg struct {
		id      string
		name    string
		output  string
		isError bool
	}

	// tokenUsageMsg reports the token accounting of a call.
	tokenUsageMsg struct{ usage provider.Usage }

	// errorMsg reports a run that failed.
	errorMsg struct{ err error }

	// noticeMsg carries a remark of the session itself: something the
	// harness did, not something the model said.
	noticeMsg struct{ text string }

	// compactedMsg reports that the head of the conversation was
	// summarized to make room in the context window.
	compactedMsg struct {
		replaced int
		kept     int
	}

	// runFinishedMsg reports that the run returned.
	runFinishedMsg struct{ resp *provider.Response }

	// subagentStartedMsg reports that a subagent began to run.
	subagentStartedMsg struct{ name string }

	// subagentActivityMsg reports what a running subagent is doing.
	subagentActivityMsg struct {
		name     string
		activity string
	}

	// subagentFinishedMsg reports that a subagent returned its result.
	subagentFinishedMsg struct {
		name  string
		usage provider.Usage
	}

	// subagentFailedMsg reports that a subagent failed.
	subagentFailedMsg struct {
		name string
		err  error
	}

	// runtimeNoticeMsg is a hook or MCP failure from a session. The tab
	// is nil for a message delivered to the active tab directly.
	runtimeNoticeMsg struct {
		tab  *tab
		text string
	}

	// runtimeNoticesClosed ends the notice reader of a tab.
	runtimeNoticesClosed struct{ tab *tab }

	// tabEventMsg carries a sink event tagged with the tab that produced
	// it.
	tabEventMsg struct {
		tab *tab
		msg tea.Msg
	}

	// tabRequestMsg carries an approval or plan request tagged with the
	// tab whose tool is waiting for the answer.
	tabRequestMsg struct {
		tab *tab
		msg tea.Msg
	}

	// tabClosedMsg ends the event reader of a closed tab.
	tabClosedMsg struct{ tab *tab }
)

// textCoalesceWindow is how long text deltas may gather before they
// become one message. A streaming answer arrives token by token;
// without coalescing every token is its own Bubble Tea message and
// its own full redraw.
const textCoalesceWindow = 16 * time.Millisecond

// eventSink carries the events of a run into the Bubble Tea event loop.
//
// The loop calls the sink from its own goroutine, so every event is
// pushed onto a channel and picked up by the program. Text deltas are
// the exception: they gather in a buffer for up to
// textCoalesceWindow and flush as one message — immediately before
// any other event, so the order of events never changes.
type eventSink struct {
	ch        chan tea.Msg
	done      chan struct{}
	closeOnce sync.Once

	mu      sync.Mutex
	pending strings.Builder
	timer   *time.Timer
}

// newEventSink returns a sink with a buffered channel.
func newEventSink() *eventSink {
	return &eventSink{
		ch:   make(chan tea.Msg, eventChannelSize),
		done: make(chan struct{}),
	}
}

// close ends the reader of the sink. It is safe to call more than once.
//
// Pending text flushes before done closes, under the lock, with a
// bounded wait: closing done first would let the flush's select
// drop the last coalesced delta even with channel room to spare.
func (s *eventSink) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.pending.Len() > 0 {
		text := s.pending.String()
		s.pending.Reset()
		select {
		case s.ch <- textDeltaMsg{text: text}:
		case <-time.After(100 * time.Millisecond):
		}
	}
	s.closeOnce.Do(func() { close(s.done) })
}

// push hands an event to the program.
//
// The push gives up when the session ends, so a late event cannot block
// the loop that produced it. Pending text flushes first, under the
// same lock the timer flush takes, so events keep their order.
func (s *eventSink) push(msg tea.Msg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushTextLocked()
	select {
	case s.ch <- msg:
	case <-s.done:
	}
}

// flushTextLocked sends the gathered text deltas as one message.
// The caller holds s.mu; the send gives up when the sink is closed.
func (s *eventSink) flushTextLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.pending.Len() == 0 {
		return
	}
	text := s.pending.String()
	s.pending.Reset()
	select {
	case s.ch <- textDeltaMsg{text: text}:
	case <-s.done:
	}
}

// flushText sends the gathered deltas now (the coalesce timer).
func (s *eventSink) flushText() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushTextLocked()
}

// TextDelta implements provider.EventSink.
func (s *eventSink) TextDelta(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	s.pending.WriteString(text)
	if s.timer == nil {
		s.timer = time.AfterFunc(textCoalesceWindow, s.flushText)
	}
	s.mu.Unlock()
}

// ThinkingBlock implements agent.ThinkingSink.
func (s *eventSink) ThinkingBlock(text string) {
	s.push(thinkingMsg{text: text})
}

// ToolCallStarted implements provider.EventSink.
func (s *eventSink) ToolCallStarted(id, name string) {
	s.push(toolCallStartedMsg{id: id, name: name})
}

// ToolCallDelta implements provider.EventSink.
func (s *eventSink) ToolCallDelta(id, argumentsFragment string) {
	s.push(toolCallDeltaMsg{id: id, fragment: argumentsFragment})
}

// ToolCallCompleted implements provider.EventSink.
func (s *eventSink) ToolCallCompleted(id, name string, arguments map[string]any) {
	s.push(toolCallCompletedMsg{id: id, name: name, args: arguments})
}

// ToolResult implements provider.EventSink.
func (s *eventSink) ToolResult(id, name, output string, isError bool) {
	s.push(toolResultMsg{id: id, name: name, output: output, isError: isError})
}

// TokenUsage implements provider.EventSink.
func (s *eventSink) TokenUsage(usage provider.Usage) {
	s.push(tokenUsageMsg{usage: usage})
}

// Notice implements agent.NoticeSink.
//
// A remark of the session is not model output, so it goes into the stream
// as a remark: the user sees what the harness did and why.
func (s *eventSink) Notice(text string) {
	s.push(noticeMsg{text: text})
}

// Compacted implements agent.CompactionSink.
//
// The compaction is not model output, it is something the session did, so
// it reaches the conversation as a note and not as an answer.
func (s *eventSink) Compacted(replaced, kept int) {
	s.push(compactedMsg{replaced: replaced, kept: kept})
}

// SubagentStarted implements agent.SubagentSink.
//
// A running subagent has to be visible: the user has to know that something
// is running and which one it is.
func (s *eventSink) SubagentStarted(name string) {
	s.push(subagentStartedMsg{name: name})
}

// SubagentActivity implements agent.SubagentSink.
func (s *eventSink) SubagentActivity(name, activity string) {
	s.push(subagentActivityMsg{name: name, activity: activity})
}

// SubagentFinished implements agent.SubagentSink.
func (s *eventSink) SubagentFinished(name string, usage provider.Usage) {
	s.push(subagentFinishedMsg{name: name, usage: usage})
}

// SubagentFailed implements agent.SubagentSink.
func (s *eventSink) SubagentFailed(name string, err error) {
	s.push(subagentFailedMsg{name: name, err: err})
}

// Error reports a failed run.
func (s *eventSink) Error(err error) {
	s.push(errorMsg{err: err})
}

// finish reports that the run returned.
func (s *eventSink) finish(resp *provider.Response) {
	s.push(runFinishedMsg{resp: resp})
}

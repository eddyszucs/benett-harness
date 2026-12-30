package tui

import (
	"testing"
	"time"
)

// TestSinkCoalescesTextDeltasBeforeOtherEvents pins the streaming
// diet: consecutive text deltas gather into one message (or, if the
// timer fires between them under load, arrive in order as two),
// and the gather always flushes ahead of the next event so the
// concatenated text precedes the tool result.
func TestSinkCoalescesTextDeltasBeforeOtherEvents(t *testing.T) {
	sink := newEventSink()
	defer sink.close()

	sink.TextDelta("one ")
	sink.TextDelta("two ")
	sink.ToolResult("call-1", "read_file", "contents", false)

	var text string
	deadline := time.After(2 * time.Second)
	for {
		select {
		case msg := <-sink.ch:
			switch msg := msg.(type) {
			case textDeltaMsg:
				text += msg.text
			case toolResultMsg:
				if msg.id != "call-1" {
					t.Fatalf("tool result id = %q, want call-1", msg.id)
				}
				if text != "one two " {
					t.Errorf("text before the result = %q, want the deltas concatenated in order", text)
				}
				return
			default:
				t.Fatalf("message is %#v, want text then the tool result", msg)
			}
		case <-deadline:
			t.Fatal("the tool result never arrived")
		}
	}
}

// TestSinkCloseDoesNotDeadlockOnAFullChannel pins the lock order:
// a producer blocked sending on a full channel must not stop close
// from signaling done (close used to need the buffer lock the
// blocked sender held across its send).
func TestSinkCloseDoesNotDeadlockOnAFullChannel(t *testing.T) {
	sink := newEventSink()
	// Fill the channel and block the producer on it (no reader).
	go func() {
		for i := 0; i < 200; i++ {
			sink.push(noticeMsg{text: "x"})
		}
	}()
	time.Sleep(50 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		sink.close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("close deadlocked against a sender blocked on a full channel")
	}
	// A racing second close is a no-op, not a double-close panic.
	sink.close()
}

// TestSinkFlushesTextOnTheTimer checks that a delta with no
// following event still reaches the program within the coalesce
// window.
func TestSinkFlushesTextOnTheTimer(t *testing.T) {
	sink := newEventSink()
	defer sink.close()

	sink.TextDelta("later")
	select {
	case msg := <-sink.ch:
		delta, ok := msg.(textDeltaMsg)
		if !ok || delta.text != "later" {
			t.Fatalf("message is %#v, want the flushed delta", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the timer flush never delivered the delta")
	}
}

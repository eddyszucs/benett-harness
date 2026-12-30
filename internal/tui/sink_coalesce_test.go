package tui

import (
	"testing"
	"time"
)

// TestSinkCoalescesTextDeltasBeforeOtherEvents pins the streaming
// diet: consecutive text deltas gather into one message, and the
// gather flushes ahead of the next event so delivery order never
// changes.
func TestSinkCoalescesTextDeltasBeforeOtherEvents(t *testing.T) {
	sink := newEventSink()
	defer sink.close()

	sink.TextDelta("one ")
	sink.TextDelta("two ")
	sink.ToolResult("call-1", "read_file", "contents", false)

	select {
	case msg := <-sink.ch:
		delta, ok := msg.(textDeltaMsg)
		if !ok {
			t.Fatalf("first message is %#v, want the coalesced text delta", msg)
		}
		if delta.text != "one two " {
			t.Errorf("coalesced text = %q, want the deltas concatenated", delta.text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the coalesced delta never arrived")
	}

	select {
	case msg := <-sink.ch:
		result, ok := msg.(toolResultMsg)
		if !ok || result.id != "call-1" {
			t.Fatalf("second message is %#v, want the tool result after the text", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the tool result never arrived")
	}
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

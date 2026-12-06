package agent

import (
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestBoundToolResultCapsAndAnnounces(t *testing.T) {
	got := boundToolResult(strings.Repeat("a", 100), 20)
	if !strings.Contains(got, "truncated 80 bytes") {
		t.Fatalf("the result does not announce its cut: %q", got)
	}
	if len(got) > 20+len("\n… [truncated 80 bytes]") {
		t.Fatalf("the result is too large: %d bytes", len(got))
	}
}

func TestBoundToolResultDoesNotSplitUTF8(t *testing.T) {
	got := boundToolResult(strings.Repeat("é", 20), 5)
	if !strings.Contains(got, "truncated") {
		t.Fatalf("the result was not cut: %q", got)
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("the cut split a rune: %q", got)
	}
}

func TestTheLoopUsesTheResultCap(t *testing.T) {
	loop := &Loop{maxResultBytes: 12}
	msg := loop.result(provider.Content{ID: "1", Name: "tool"}, "0123456789abcdef", false)
	if len(msg.Content) != 1 {
		t.Fatalf("the result has %d blocks, want 1", len(msg.Content))
	}
	if !strings.Contains(msg.Content[0].Text, "truncated") {
		t.Errorf("the loop did not cap the result: %q", msg.Content[0].Text)
	}
}

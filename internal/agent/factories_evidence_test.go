package agent

import (
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/limit"
)

func TestObservedOutputCapCapsTheEvidence(t *testing.T) {
	short := "ok"
	if got := limit.Truncated(short, 16, "\n… [truncated for the factory evidence]"); got != short {
		t.Errorf("a short text was changed: %q", got)
	}

	long := strings.Repeat("a", 64)
	got := limit.Truncated(long, 16, "\n… [truncated for the factory evidence]")
	if len(got) < 16 {
		t.Fatalf("the cut is too short: %q", got)
	}
	if !strings.HasPrefix(got, strings.Repeat("a", 16)) {
		t.Errorf("the head was not kept: %q", got)
	}
	if !strings.Contains(got, "truncated") {
		t.Errorf("the cut is not announced: %q", got)
	}
}

func TestShellExitStatusReadsTheStatusOfTheTool(t *testing.T) {
	cases := map[string]int{
		"output\nexit status 0":    0,
		"output\nexit status 1":    1,
		"ok\n":                     -1,
		"exit status not-a-number": -1,
	}
	for output, want := range cases {
		if got := shellExitStatus(output); got != want {
			t.Errorf("shellExitStatus(%q) = %d, want %d", output, got, want)
		}
	}
}

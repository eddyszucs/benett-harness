//go:build windows

package sandbox

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestWindowsRestrictedTokenSmoke(t *testing.T) {
	workDir := t.TempDir()
	sb, err := Resolve(Config{Level: LevelWorkspaceWrite}, workDir)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(sb.Capability(), "degraded") {
		t.Errorf("Capability = %q, want the degraded Windows label", sb.Capability())
	}

	cmd := exec.Command("cmd", "/c", "echo hi")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := sb.Wrap(cmd); err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if err := cmd.Start(); err != nil {
		sb.Release(cmd)
		t.Fatalf("Start under a restricted token: %v", err)
	}
	// Release closes the token; a second Release must be safe.
	sb.Release(cmd)
	sb.Release(cmd)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("Wait: %v (output %q)", err, out.String())
	}
	if !strings.Contains(out.String(), "hi") {
		t.Errorf("output = %q, want the echo output", out.String())
	}
}

func TestWindowsRejectsUnenforceableRequests(t *testing.T) {
	workDir := t.TempDir()
	sb, err := Resolve(Config{Level: LevelReadOnly, Network: true}, workDir)
	if err == nil {
		t.Fatalf("Resolve(read-only) succeeded with capability %q, want an error", sb.Capability())
	}
	if !strings.Contains(err.Error(), "--sandbox full") {
		t.Errorf("error = %q, want a suggestion to pass --sandbox full", err)
	}
}

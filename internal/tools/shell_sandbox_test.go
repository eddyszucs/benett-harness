package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/sandbox"
)

// TestMain lets the Linux sandbox tests run the hidden launcher through
// the test binary: the shell tool's sandbox wrap rewrites the command to
// this executable with the __sandbox subcommand, exactly as in the
// sandbox package's tests. Without it the re-exec runs the whole test
// suite again instead of the launcher.
func TestMain(m *testing.M) {
	if sandbox.Main(os.Args) {
		return
	}
	os.Exit(m.Run())
}

// scratchOutsideTemp returns a directory outside the temp directory, because
// the temp directory is always writable and cannot show that the shell
// sandbox refuses a write. It lives under the home directory and is removed
// at the end of the test.
func scratchOutsideTemp(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory to place an outside-write test: %v", err)
	}
	dir, err := os.MkdirTemp(home, ".benett-tools-sandbox-test-")
	if err != nil {
		t.Skipf("cannot create a scratch directory under the home directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	temp := filepath.Clean(os.TempDir())
	if rel, err := filepath.Rel(temp, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Skipf("the home scratch directory %s lies under the temp directory %s", dir, temp)
	}
	return dir
}

func TestShellToolSandboxFencesOutsideWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows v1 is degraded on purpose: the restricted token strips
		// privileges but does not fence same-user ACL writes, so the
		// command runs and the file is written. The capability says so.
		workDir := t.TempDir()
		outside := t.TempDir()
		sb, err := sandbox.Resolve(sandbox.Config{Level: sandbox.LevelWorkspaceWrite}, workDir)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if !strings.Contains(sb.Capability(), "degraded") {
			t.Errorf("Capability = %q, want the degraded Windows label", sb.Capability())
		}
		sh := NewShell(30*time.Second, WithWorkDir(workDir), WithSandbox(sb))
		target := filepath.Join(outside, "outside.txt")
		out, err := sh.Run(context.Background(), map[string]any{"command": `echo hi > "` + target + `"`})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !strings.Contains(out, "exit status 0") {
			t.Fatalf("the command did not succeed under the degraded sandbox: %s", out)
		}
		if _, statErr := os.Stat(target); statErr != nil {
			t.Errorf("the outside file was not written in degraded mode: %v", statErr)
		}
		return
	}

	t.Setenv("GOCACHE", "")
	base := scratchOutsideTemp(t)
	workDir := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{workDir, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sb, err := sandbox.Resolve(sandbox.Config{Level: sandbox.LevelWorkspaceWrite}, workDir)
	if err != nil {
		t.Skipf("OS sandbox unavailable: %v", err)
	}
	sh := NewShell(30*time.Second, WithWorkDir(workDir), WithSandbox(sb))

	target := filepath.Join(outside, "outside.txt")
	out, err := sh.Run(context.Background(), map[string]any{
		"command": "printf hi > '" + target + "'",
	})
	if err != nil {
		t.Fatalf("Run outside: %v", err)
	}
	if strings.Contains(out, "exit status 0") {
		t.Fatalf("the shell wrote outside the workspace: %s", out)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Errorf("the outside file exists after the fenced command: stat err = %v", statErr)
	}
	lower := strings.ToLower(out)
	if !strings.Contains(lower, "permission") && !strings.Contains(lower, "denied") &&
		!strings.Contains(lower, "read-only") && !strings.Contains(lower, "operation not permitted") {
		t.Errorf("output = %q, want a sandbox permission failure", out)
	}

	inside := filepath.Join(workDir, "inside.txt")
	out, err = sh.Run(context.Background(), map[string]any{
		"command": "printf hi > '" + inside + "'",
	})
	if err != nil {
		t.Fatalf("Run inside: %v", err)
	}
	if !strings.Contains(out, "exit status 0") {
		t.Fatalf("the shell did not write inside the workspace: %s", out)
	}
	if _, err := os.Stat(inside); err != nil {
		t.Errorf("the inside file was not written: %v", err)
	}
}

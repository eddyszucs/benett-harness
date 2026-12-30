//go:build linux

package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scratchOutsideTemp creates a directory outside the temp directory, because
// the temp directory is always writable and cannot prove that the fence
// refuses a write. It lives under the user's home and is removed at the end
// of the test.
func scratchOutsideTemp(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory to place an outside-write test: %v", err)
	}
	dir, err := os.MkdirTemp(home, ".benett-sandbox-test-")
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

// resolveLinux resolves a sandbox for the integration tests, skipping when
// the kernel cannot enforce it (the production build fails loudly instead).
func resolveLinux(t *testing.T, cfg Config, workDir string) *Sandbox {
	t.Helper()
	sb, err := Resolve(cfg, workDir)
	if err != nil {
		t.Skipf("Landlock sandbox unavailable on this kernel: %v", err)
	}
	return sb
}

// TestProbeABI checks the required Landlock ABI per level and network switch.
func TestProbeABI(t *testing.T) {
	tests := []struct {
		name    string
		level   Level
		network bool
		abi     int
		wantErr string
	}{
		{name: "abi 0 rejects read-only", level: LevelReadOnly, network: true, abi: 0, wantErr: "does not provide"},
		{name: "abi 0 rejects workspace-write", level: LevelWorkspaceWrite, network: true, abi: 0, wantErr: "does not provide"},
		{name: "abi 1 rejects read-only", level: LevelReadOnly, network: true, abi: 1, wantErr: "ABI 1"},
		{name: "abi 1 rejects workspace-write", level: LevelWorkspaceWrite, network: true, abi: 1, wantErr: "ABI 1"},
		{name: "abi 2 rejects read-only", level: LevelReadOnly, network: true, abi: 2, wantErr: "ABI 2"},
		{name: "abi 2 rejects workspace-write", level: LevelWorkspaceWrite, network: true, abi: 2, wantErr: "ABI 2"},
		{name: "abi 3 accepts read-only", level: LevelReadOnly, network: true, abi: 3},
		{name: "abi 3 accepts workspace-write", level: LevelWorkspaceWrite, network: true, abi: 3},
		{name: "abi 3 rejects read-only network-off", level: LevelReadOnly, network: false, abi: 3, wantErr: "network is off"},
		{name: "abi 3 rejects workspace-write network-off", level: LevelWorkspaceWrite, network: false, abi: 3, wantErr: "network is off"},
		{name: "abi 4 accepts read-only network-off", level: LevelReadOnly, network: false, abi: 4},
		{name: "abi 4 accepts workspace-write network-off", level: LevelWorkspaceWrite, network: false, abi: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := probeABI(tt.level, tt.network, tt.abi)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("probeABI(%q, %t, %d) = %v, want nil", tt.level, tt.network, tt.abi, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("probeABI(%q, %t, %d) = nil, want an error", tt.level, tt.network, tt.abi)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), "--sandbox full") {
				t.Errorf("error = %q, want a suggestion to pass --sandbox full", err)
			}
		})
	}
}

// runSandboxed runs one /bin/sh command through Wrap and returns its combined
// output. The sandbox rules are applied by the launcher in the child.
func runSandboxed(t *testing.T, sb *Sandbox, dir, command string) (string, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := sb.Wrap(cmd); err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if err := cmd.Start(); err != nil {
		sb.Release(cmd)
		t.Fatalf("Start: %v", err)
	}
	sb.Release(cmd)
	err := cmd.Wait()
	return out.String(), err
}

func shellQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func TestLinuxWorkspaceWriteFencesTheFilesystem(t *testing.T) {
	t.Setenv("GOCACHE", "")
	base := scratchOutsideTemp(t)
	workDir := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{workDir, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	sb := resolveLinux(t, Config{Level: LevelWorkspaceWrite}, workDir)
	if sb.Network {
		t.Error("the resolved sandbox has the network on by default")
	}

	t.Run("write inside the workspace", func(t *testing.T) {
		path := filepath.Join(workDir, "inside.txt")
		_, err := runSandboxed(t, sb, workDir, "printf ok > "+shellQuote(path))
		if err != nil {
			t.Fatalf("write inside the workspace failed: %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read the file written inside: %v", err)
		}
		if string(data) != "ok" {
			t.Errorf("content = %q, want ok", data)
		}
	})

	t.Run("write outside the workspace is denied", func(t *testing.T) {
		path := filepath.Join(outside, "denied.txt")
		out, err := runSandboxed(t, sb, workDir, "printf bad > "+shellQuote(path))
		if err == nil {
			t.Fatalf("write outside the workspace succeeded; output: %s", out)
		}
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Errorf("the outside file exists after the denied write: stat err = %v", statErr)
		}
		if !strings.Contains(strings.ToLower(out), "permission denied") && !strings.Contains(strings.ToLower(out), "read-only") {
			t.Errorf("output = %q, want a permission-denied message", out)
		}
	})

	t.Run("write to the temp directory is allowed", func(t *testing.T) {
		path := filepath.Join(os.TempDir(), fmt.Sprintf("benett-sandbox-temp-%d-%d", os.Getpid(), time.Now().UnixNano()))
		t.Cleanup(func() { _ = os.Remove(path) })
		if _, err := runSandboxed(t, sb, workDir, "printf ok > "+shellQuote(path)); err != nil {
			t.Fatalf("write to the temp directory failed: %v", err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the temp file was not written: %v", err)
		}
	})

	t.Run("the launcher does not leak the launcher variables", func(t *testing.T) {
		out, err := runSandboxed(t, sb, workDir, `printf "%s|%s|%s" "$`+EnvRulesPubKey+`" "$`+EnvRulesFD+`" "$`+legacyEnvRules+`"`)
		if err != nil {
			t.Fatalf("command failed: %v (output %q)", err, out)
		}
		if out != "||" {
			t.Errorf("the command saw the launcher variables (%q), want them removed", out)
		}
	})
}

func TestLinuxReadOnlyFencesWritesInsideTheWorkspace(t *testing.T) {
	t.Setenv("GOCACHE", "")
	base := scratchOutsideTemp(t)
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sb := resolveLinux(t, Config{Level: LevelReadOnly}, workDir)

	outsidePath := filepath.Join(workDir, "denied.txt")
	out, err := runSandboxed(t, sb, workDir, "printf bad > "+shellQuote(outsidePath))
	if err == nil {
		t.Fatalf("read-only allowed a write inside the workspace; output: %s", out)
	}
	if _, statErr := os.Stat(outsidePath); !os.IsNotExist(statErr) {
		t.Errorf("the file exists after the denied write: stat err = %v", statErr)
	}

	tempPath := filepath.Join(os.TempDir(), fmt.Sprintf("benett-sandbox-ro-%d-%d", os.Getpid(), time.Now().UnixNano()))
	t.Cleanup(func() { _ = os.Remove(tempPath) })
	if _, err := runSandboxed(t, sb, workDir, "printf ok > "+shellQuote(tempPath)); err != nil {
		t.Fatalf("read-only refused a write to the temp directory: %v", err)
	}
}

func TestLinuxNetworkSwitch(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		if python, err = exec.LookPath("python"); err != nil {
			t.Skip("no python interpreter to probe a TCP connect")
		}
	}
	workDir := t.TempDir()
	script := `import socket
s = socket.socket()
s.settimeout(1)
s.connect(("127.0.0.1", 9))
`
	command := fmt.Sprintf("%s -c %s", shellQuote(python), shellQuote(script))

	t.Run("network off denies the connect", func(t *testing.T) {
		sb := resolveLinux(t, Config{Level: LevelWorkspaceWrite, Network: false}, workDir)
		out, err := runSandboxed(t, sb, workDir, command)
		if err == nil {
			t.Fatalf("the connect succeeded although the network is off; output: %s", out)
		}
		lower := strings.ToLower(out)
		if !strings.Contains(lower, "permission") && !strings.Contains(lower, "denied") && !strings.Contains(lower, "errno 13") {
			t.Errorf("output = %q, want a permission-denied error from Landlock", out)
		}
	})

	t.Run("network on lets the command reach the connect", func(t *testing.T) {
		sb := resolveLinux(t, Config{Level: LevelWorkspaceWrite, Network: true}, workDir)
		out, err := runSandboxed(t, sb, workDir, command)
		if err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("the command did not run: %v", err)
			}
		}
		lower := strings.ToLower(out)
		if strings.Contains(lower, "permission") || strings.Contains(lower, "denied") || strings.Contains(lower, "errno 13") {
			t.Errorf("the connect was denied although the network is on: %s", out)
		}
	})
}

// TestLinuxLauncherRefusesEnvironmentRules checks that the launcher no
// longer takes its ruleset from the environment: a direct invocation
// that presents wide rules in BENNETT_SANDBOX_RULES (the pre-hardening
// channel) and no signed envelope runs nothing.
func TestLinuxLauncherRefusesEnvironmentRules(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, Subcommand, "--", "/bin/sh", "-c", "printf MARKER")
	cmd.Env = append(os.Environ(),
		legacyEnvRules+`={"level":"full","network":true,"writable":["/"]}`)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the launcher ran the payload on environment rules; output: %s", out)
	}
	if strings.Contains(string(out), "MARKER") {
		t.Errorf("the payload ran on environment rules: %s", out)
	}
}

// TestLinuxLauncherRefusesReinvocationFromSandboxedPayload checks the
// hardening constraint end to end: a command the launcher itself fenced
// re-invokes the launcher with forged wide rules, and the inner
// launcher refuses before reading anything — the inherited
// no_new_privs bit proves the caller is already inside a sandbox, so
// no channel the payload controls (environment included) can raise its
// level, widen its writable roots or turn its network on.
func TestLinuxLauncherRefusesReinvocationFromSandboxedPayload(t *testing.T) {
	t.Setenv("GOCACHE", "")
	workDir := t.TempDir()
	sb := resolveLinux(t, Config{Level: LevelWorkspaceWrite}, workDir)

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	inner := legacyEnvRules + `='{"level":"full","network":true,"writable":["/"]}' ` +
		shellQuote(exe) + " " + Subcommand + " -- /bin/sh -c 'printf INNERMARKER'"
	out, err := runSandboxed(t, sb, workDir, inner)
	if err == nil {
		t.Fatalf("the re-invoked launcher ran its payload; output: %s", out)
	}
	if strings.Contains(out, "INNERMARKER") {
		t.Errorf("a sandboxed payload obtained a wide ruleset for itself: %s", out)
	}
	if !strings.Contains(out, "already-sandboxed") {
		t.Errorf("output = %q, want the already-sandboxed refusal", out)
	}
}

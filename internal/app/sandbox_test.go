package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
)

// writeOutsideCommand returns a shell command in the syntax of the active
// platform shell that writes a marker file at path.
func writeOutsideCommand(path string) string {
	if runtime.GOOS == "windows" {
		return `echo hi > "` + path + `"`
	}
	return "printf hi > '" + path + "'"
}

func TestBuildSandboxFullLeavesTheShellUnrestricted(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{"sandbox":{"level":"full"}}`)

	session, err := Build(Options{Version: "test", Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	info := session.PermissionsInfo()
	if info.SandboxLevel != "full" || info.SandboxCapability != "none (full)" {
		t.Errorf("sandbox info = %q (%q), want full (none (full))", info.SandboxLevel, info.SandboxCapability)
	}

	shellTool, ok := session.Tools.Get("shell")
	if !ok {
		t.Fatal("the session has no shell tool")
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "outside.txt")
	out, err := shellTool.Run(context.Background(), map[string]any{
		"command": writeOutsideCommand(target),
	})
	if err != nil {
		t.Fatalf("shell Run: %v", err)
	}
	if !strings.Contains(out, "exit status 0") {
		t.Fatalf("the full level did not run the command: %s", out)
	}
	if _, err := os.Stat(target); err != nil {
		t.Errorf("the full level did not write the outside file: %v", err)
	}
}

func TestBuildSandboxFlagOverridesConfig(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	t.Run("flag full overrides config read-only", func(t *testing.T) {
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{"sandbox":{"level":"read-only"}}`)
		session, err := Build(Options{
			Version: "test", Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work,
			Sandbox: "full",
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer session.Close("test")
		if info := session.PermissionsInfo(); info.SandboxLevel != "full" {
			t.Errorf("sandbox level = %q, want the flag full to beat the config", info.SandboxLevel)
		}
	})

	t.Run("flag workspace-write overrides config full", func(t *testing.T) {
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{"sandbox":{"level":"full"}}`)
		session, err := Build(Options{
			Version: "test", Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work,
			Sandbox: "workspace-write",
		})
		if err != nil {
			// On a platform that cannot enforce the level the build must
			// fail loudly with a sandbox error, never silently run without
			// the fence.
			if strings.Contains(err.Error(), "sandbox") {
				t.Skipf("this machine cannot enforce workspace-write: %v", err)
			}
			t.Fatalf("Build: %v", err)
		}
		defer session.Close("test")
		info := session.PermissionsInfo()
		if info.SandboxLevel != "workspace-write" {
			t.Errorf("sandbox level = %q, want workspace-write from the flag", info.SandboxLevel)
		}
		if info.SandboxCapability == "" || info.SandboxCapability == "none (full)" {
			t.Errorf("sandbox capability = %q, want the platform enforcement mode", info.SandboxCapability)
		}
	})

	t.Run("invalid flag fails the build", func(t *testing.T) {
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{}`)
		_, err := Build(Options{
			Version: "test", Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work,
			Sandbox: "wide-open",
		})
		if err == nil {
			t.Fatal("Build accepted an unknown sandbox level")
		}
		if !strings.Contains(err.Error(), "--sandbox") {
			t.Errorf("error = %q, want it to name the flag", err)
		}
	})
}

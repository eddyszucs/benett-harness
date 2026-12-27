package app

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/trust"
)

// TestTrustProjectDoesNotLeakToAResumedSessionInAnotherDirectory checks that
// --trust-project stays with the directory that was invoked: a session
// recorded in another directory is neither trusted nor persisted as trusted.
func TestTrustProjectDoesNotLeakToAResumedSessionInAnotherDirectory(t *testing.T) {
	home, workA := appTestEnv(t)
	workB := t.TempDir()
	restoreWorkDir(t)
	if err := os.Chdir(workA); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	store := sessionsStore(t, home)
	const id = "20261122-153000-a3f1"
	seedSessionAt(t, store, id, "first task", workB, time.Now())

	resume := id
	var stdout, stderr bytes.Buffer
	err := Run(&stdout, &stderr, Options{
		Model:        "minimax/MiniMax-M3.1-Flash",
		Resume:       &resume,
		TrustProject: true,
		Print:        "hi",
	})
	if err == nil {
		t.Fatal("Run returned no error without an API key")
	}
	if !strings.Contains(err.Error(), "MINIMAX_API_KEY") {
		t.Fatalf("error = %q, want the run to reach the build and stop at the missing key", err)
	}

	trustStore := trust.NewStore(filepath.Join(home, config.DirName))
	if trustStore.IsTrusted(workB) {
		t.Error("--trust-project trusted the directory of the resumed session")
	}
	if trustStore.IsTrusted(workA) {
		t.Error("--trust-project persisted trust for the invoked directory on a foreign resume")
	}
}

// TestTrustProjectTrustsTheInvokedProjectOnResume is the positive control:
// a session recorded in the invoked directory is trusted and persisted.
func TestTrustProjectTrustsTheInvokedProjectOnResume(t *testing.T) {
	home, workA := appTestEnv(t)
	restoreWorkDir(t)
	if err := os.Chdir(workA); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	store := sessionsStore(t, home)
	const id = "20261122-153000-a3f1"
	seedSessionAt(t, store, id, "first task", workA, time.Now())

	resume := id
	var stdout, stderr bytes.Buffer
	err := Run(&stdout, &stderr, Options{
		Model:        "minimax/MiniMax-M3.1-Flash",
		Resume:       &resume,
		TrustProject: true,
		Print:        "hi",
	})
	if err == nil {
		t.Fatal("Run returned no error without an API key")
	}
	if !strings.Contains(err.Error(), "MINIMAX_API_KEY") {
		t.Fatalf("error = %q, want the run to reach the build and stop at the missing key", err)
	}

	trustStore := trust.NewStore(filepath.Join(home, config.DirName))
	if !trustStore.IsTrusted(workA) {
		t.Error("--trust-project did not trust the invoked project on resume")
	}
}

// TestTrustProjectDoesNotLeakToANamedForkInAnotherDirectory checks the same
// rule for a named fork: the source's directory is not trusted by the flag
// of the invoked directory.
func TestTrustProjectDoesNotLeakToANamedForkInAnotherDirectory(t *testing.T) {
	home, workA := appTestEnv(t)
	workB := t.TempDir()
	restoreWorkDir(t)
	if err := os.Chdir(workA); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	store := sessionsStore(t, home)
	const src = "20261122-153000-a3f1"
	seedForkSource(t, store, src, workB, "first prompt", "second prompt")

	fork := src
	var stdout, stderr bytes.Buffer
	err := Run(&stdout, &stderr, Options{
		Model:        "minimax/MiniMax-M3.1-Flash",
		Fork:         &fork,
		TrustProject: true,
		Print:        "hi",
	})
	if err == nil {
		t.Fatal("Run returned no error without an API key")
	}
	if !strings.Contains(err.Error(), "MINIMAX_API_KEY") {
		t.Fatalf("error = %q, want the run to reach the build and stop at the missing key", err)
	}

	trustStore := trust.NewStore(filepath.Join(home, config.DirName))
	if trustStore.IsTrusted(workB) {
		t.Error("--trust-project trusted the directory of the fork source")
	}
	if trustStore.IsTrusted(workA) {
		t.Error("--trust-project persisted trust for the invoked directory on a foreign fork")
	}
}

// TestSameCanonicalWorkDirFoldsCaseOnCaseInsensitivePlatforms checks that the
// trust gate compares canonical roots without regard to case on the platforms
// whose filesystem folds case, and that an error still fails closed.
func TestSameCanonicalWorkDirFoldsCaseOnCaseInsensitivePlatforms(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("the filesystem folds case only on Windows and macOS")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "ProjectDir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	variant := filepath.Join(base, "projectdir")
	if !sameCanonicalWorkDir(dir, variant) {
		t.Errorf("sameCanonicalWorkDir(%q, %q) = false, want true", dir, variant)
	}
	other := filepath.Join(base, "OtherDir")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if sameCanonicalWorkDir(dir, other) {
		t.Errorf("sameCanonicalWorkDir(%q, %q) = true, want false", dir, other)
	}
	if sameCanonicalWorkDir(dir, filepath.Join(base, "missing")) {
		t.Error("sameCanonicalWorkDir with a missing directory = true, want false")
	}
}

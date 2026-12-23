package app

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/trust"
)

// TestSessionOpenerForwardsEffort checks that a session opened for a tab
// receives the --effort override of the command line.
func TestSessionOpenerForwardsEffort(t *testing.T) {
	home, workA := appTestEnv(t)
	workB := t.TempDir()
	restoreWorkDir(t)
	clearOtherProviderKeys(t)
	t.Setenv(config.EnvEffort, "")
	t.Setenv("MINIMAX_API_KEY", "test-key")

	store := sessionsStore(t, home)
	const id = "20261122-153000-eff1"
	seedSessionAt(t, store, id, "first task", workB, time.Now())

	pathsA, err := config.ResolvePaths(workA)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	trustStore := trust.NewStore(pathsA.UserDir)

	base := Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		Effort:  "high",
		WorkDir: workA,
	}

	opener := newSessionOpener(context.Background(), base, io.Discard, trustStore, workA)
	opened, err := opener.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer opener.closeAll()
	defer opened.Close()

	if opened.Effort == nil {
		t.Fatal("the opened session has no effort getter")
	}
	if got := opened.Effort(); got != "high" {
		t.Errorf("opened effort = %q, want the --effort override high", got)
	}
	if got := opened.Loop.Effort(); got != "high" {
		t.Errorf("loop effort = %q, want the --effort override high", got)
	}
}

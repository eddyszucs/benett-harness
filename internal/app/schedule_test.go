package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

func TestSessionsPersistTheirSchedulesBySessionID(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	first, err := Build(Options{Version: "test", Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if first.Scheduler == nil {
		t.Fatal("the session has no scheduler")
	}
	wantPath := filepath.Join(home, ".benett", "schedules", first.SessionID+".json")
	if got := first.Scheduler.PersistPath; got != wantPath {
		t.Errorf("scheduler persist path = %q, want %q", got, wantPath)
	}

	// The scheduler starts with the session and stops with it.
	first.Loop.StartSession(context.Background())
	if !first.Scheduler.Running() {
		t.Fatal("the scheduler is not running after StartSession")
	}
	if _, err := first.Scheduler.CreateSchedule(tools.ScheduleSpec{
		Kind:     "interval",
		Prompt:   "check the deploy",
		Interval: 5 * time.Minute,
	}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if err := first.Close("test"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if first.Scheduler.Running() {
		t.Error("the scheduler still runs after the session closed")
	}

	// Resuming the session loads the loops it saved.
	id := first.SessionID
	resumed, err := Build(Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
		Resume:  &id,
	})
	if err != nil {
		t.Fatalf("Build resumed: %v", err)
	}
	defer resumed.Close("test")

	if got := resumed.Scheduler.PersistPath; got != wantPath {
		t.Errorf("resumed scheduler persist path = %q, want %q", got, wantPath)
	}
	if got := len(resumed.Scheduler.ListSchedules()); got != 0 {
		t.Errorf("the scheduler loaded %d loops before Start", got)
	}
	resumed.Loop.StartSession(context.Background())

	infos := resumed.Scheduler.ListSchedules()
	if len(infos) != 1 {
		t.Fatalf("resumed loops = %+v, want the saved interval loop", infos)
	}
	if infos[0].Prompt != "check the deploy" || infos[0].Kind != "interval" {
		t.Errorf("resumed loop = %+v, want the interval loop of the check", infos[0])
	}
	if !infos[0].Next.After(time.Now()) {
		t.Errorf("resumed loop next = %s, want a time in the future", infos[0].Next)
	}
}

func TestSessionLoopWiringSchedulesListsAndDeletes(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	list, create, remove := sessionLoopWiring(sess.Scheduler)

	id, err := create(tui.LoopSpec{Kind: "once", Prompt: "stretch", At: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if id != "1" {
		t.Errorf("created id = %q, want 1", id)
	}

	views := list()
	if len(views) != 1 {
		t.Fatalf("list = %+v, want the one loop", views)
	}
	if views[0].ID != "1" || views[0].Kind != "once" || views[0].Prompt != "stretch" || views[0].MaxRuns != 1 {
		t.Errorf("view = %+v, want the once loop", views[0])
	}

	if err := remove("1"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := list(); len(got) != 0 {
		t.Errorf("list after remove = %+v, want none", got)
	}
	if err := remove("1"); err == nil || !strings.Contains(err.Error(), "unknown loop") {
		t.Errorf("remove of an unknown id = %v, want an unknown loop error", err)
	}

	// The tools are wired to the same scheduler: loop_list reads the list.
	tool, ok := sess.Tools.Get("loop_list")
	if !ok {
		t.Fatal("the session does not register loop_list")
	}
	out, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("loop_list: %v", err)
	}
	if out != "no scheduled loops" {
		t.Errorf("loop_list = %q, want no scheduled loops", out)
	}
}

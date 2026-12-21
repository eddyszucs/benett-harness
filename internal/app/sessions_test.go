package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// sessionsStore returns the session store of a throwaway home.
func sessionsStore(t *testing.T, home string) *session.Store {
	t.Helper()
	return session.NewStore(filepath.Join(home, config.DirName, "sessions"))
}

// seedSession writes one closed transcript with a user message and an
// answer, and gives it a fixed modification time.
func seedSession(t *testing.T, store *session.Store, id, prompt string, when time.Time) {
	t.Helper()

	writer, err := store.Create(id, session.SessionInfo{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: "/work/project"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := writer.Record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: []string{prompt}},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Record(session.Event{
		Type:    session.EventAssistantMessage,
		Message: &session.MessageInfo{Blocks: []string{"the answer"}},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.Chtimes(store.Path(id), when, when); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

func TestRunSessionsListsAndSearches(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

	seedSession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedSession(t, store, "20261122-153001-b2c2", "build the orders grid", base)
	seedSession(t, store, "20261122-153002-c3d3", "write the readme", base)
	// The metadata edits touch the transcript, so the fixed times are set
	// after them: the list orders by the modification time of the file.
	if err := store.Rename("20261122-153001-b2c2", "Orders Grid"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPinned("20261122-153000-a3f1", true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetArchived("20261122-153002-c3d3", true); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"20261122-153000-a3f1", "20261122-153001-b2c2", "20261122-153002-c3d3"} {
		when := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(store.Path(id), when, when); err != nil {
			t.Fatalf("Chtimes: %v", err)
		}
	}

	t.Run("list newest first, archived hidden", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunSessions(&out, work, []string{"list"}, SessionsOptions{}); err != nil {
			t.Fatalf("RunSessions: %v", err)
		}
		got := out.String()
		if strings.Contains(got, "20261122-153002-c3d3") {
			t.Errorf("the archived session is in the default list:\n%s", got)
		}
		for _, want := range []string{"20261122-153000-a3f1", "20261122-153001-b2c2", "Orders Grid", "[pinned]", "2026-11-22"} {
			if !strings.Contains(got, want) {
				t.Errorf("the list does not contain %q:\n%s", want, got)
			}
		}
		pinnedAt := strings.Index(got, "20261122-153000-a3f1")
		newerAt := strings.Index(got, "20261122-153001-b2c2")
		if pinnedAt < 0 || newerAt < 0 || newerAt > pinnedAt {
			t.Errorf("the list is not newest first:\n%s", got)
		}
	})

	t.Run("all includes archived", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunSessions(&out, work, []string{"list"}, SessionsOptions{IncludeArchived: true}); err != nil {
			t.Fatalf("RunSessions: %v", err)
		}
		got := out.String()
		for _, want := range []string{"20261122-153002-c3d3", "[archived]"} {
			if !strings.Contains(got, want) {
				t.Errorf("the --all list does not contain %q:\n%s", want, got)
			}
		}
	})

	t.Run("json is an array of summaries", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunSessions(&out, work, nil, SessionsOptions{JSON: true}); err != nil {
			t.Fatalf("RunSessions: %v", err)
		}
		var summaries []session.Summary
		if err := json.Unmarshal(out.Bytes(), &summaries); err != nil {
			t.Fatalf("the JSON output does not parse: %v\n%s", err, out.String())
		}
		if len(summaries) != 2 {
			t.Fatalf("the JSON output holds %d summaries, want 2", len(summaries))
		}
		if summaries[0].ID != "20261122-153001-b2c2" || summaries[0].Name != "Orders Grid" {
			t.Errorf("the first summary = %+v, want the newest named session", summaries[0])
		}
		if !summaries[1].Pinned {
			t.Errorf("the second summary = %+v, want it pinned", summaries[1])
		}
	})

	t.Run("search matches prompts, titles and names", func(t *testing.T) {
		cases := []struct {
			args []string
			want string
		}{
			{args: []string{"search", "flaky"}, want: "20261122-153000-a3f1"},
			{args: []string{"search", "orders", "grid"}, want: "20261122-153001-b2c2"},
			{args: []string{"search", "readme"}, want: "20261122-153002-c3d3"}, // archived but matched with --all only
		}
		for _, tc := range cases {
			var out bytes.Buffer
			all := tc.want == "20261122-153002-c3d3"
			if err := RunSessions(&out, work, tc.args, SessionsOptions{IncludeArchived: all}); err != nil {
				t.Fatalf("RunSessions: %v", err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("search %v does not find %s:\n%s", tc.args, tc.want, out.String())
			}
		}

		var out bytes.Buffer
		if err := RunSessions(&out, work, []string{"search", "nothing"}, SessionsOptions{}); err != nil {
			t.Fatalf("RunSessions: %v", err)
		}
		if !strings.Contains(out.String(), "no sessions match") {
			t.Errorf("a miss = %q, want a friendly line", out.String())
		}
	})
}

func TestRunSessionsEmptyLibrary(t *testing.T) {
	_, work := appTestEnv(t)

	var out bytes.Buffer
	if err := RunSessions(&out, work, []string{"list"}, SessionsOptions{}); err != nil {
		t.Fatalf("RunSessions: %v", err)
	}
	if !strings.Contains(out.String(), "no sessions") {
		t.Errorf("the empty list = %q, want a friendly line", out.String())
	}

	out.Reset()
	if err := RunSessions(&out, work, []string{"list"}, SessionsOptions{JSON: true}); err != nil {
		t.Fatalf("RunSessions: %v", err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Errorf("the empty JSON list = %q, want []", out.String())
	}
}

func TestRunSessionsMutationsByIDOrName(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedSession(t, store, "20261122-153000-a3f1", "first task", base)

	run := func(args ...string) error {
		t.Helper()
		var out bytes.Buffer
		return RunSessions(&out, work, args, SessionsOptions{})
	}

	if err := run("rename", "20261122-153000-a3f1", "orders", "grid"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := run("pin", "orders grid"); err != nil {
		t.Fatalf("pin by name: %v", err)
	}
	if err := run("archive", "orders grid"); err != nil {
		t.Fatalf("archive by name: %v", err)
	}

	summary, err := store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Name != "orders grid" || !summary.Pinned || !summary.Archived {
		t.Errorf("summary after mutations = %+v, want renamed, pinned and archived", summary)
	}

	if err := run("unarchive", "orders grid"); err != nil {
		t.Fatalf("unarchive: %v", err)
	}
	if err := run("unpin", "orders grid"); err != nil {
		t.Fatalf("unpin: %v", err)
	}
	summary, err = store.GetSummary("20261122-153000-a3f1")
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Pinned || summary.Archived {
		t.Errorf("summary after unarchive/unpin = %+v, want neither", summary)
	}

	var out bytes.Buffer
	if err := RunSessions(&out, work, []string{"show", "orders grid"}, SessionsOptions{}); err != nil {
		t.Fatalf("show: %v", err)
	}
	for _, want := range []string{"20261122-153000-a3f1", "orders grid", "first task"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show does not contain %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := RunSessions(&out, work, []string{"show", "20261122-153000-a3f1"}, SessionsOptions{JSON: true}); err != nil {
		t.Fatalf("show json: %v", err)
	}
	var shown session.Summary
	if err := json.Unmarshal(out.Bytes(), &shown); err != nil {
		t.Fatalf("show JSON does not parse: %v\n%s", err, out.String())
	}
	if shown.ID != "20261122-153000-a3f1" || shown.Name != "orders grid" {
		t.Errorf("show JSON = %+v, want the session", shown)
	}

	if err := run("delete", "orders grid"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(store.Path("20261122-153000-a3f1")); !os.IsNotExist(err) {
		t.Errorf("the transcript still exists after delete (err = %v)", err)
	}

	if err := run("delete", "orders grid"); err == nil {
		t.Error("delete of a missing session returned no error")
	} else if errors.Is(err, ErrSessionsUsage) {
		t.Error("a missing session is an operational error, not a usage error")
	}
}

func TestRunSessionsUsageErrors(t *testing.T) {
	_, work := appTestEnv(t)

	cases := []struct {
		name string
		args []string
	}{
		{name: "unknown command", args: []string{"frobnicate"}},
		{name: "list with extra arguments", args: []string{"list", "extra"}},
		{name: "search without a query", args: []string{"search"}},
		{name: "rename without a target", args: []string{"rename"}},
		{name: "archive without a target", args: []string{"archive"}},
		{name: "delete with two targets", args: []string{"delete", "a", "b"}},
		{name: "show without a target", args: []string{"show"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := RunSessions(&out, work, tc.args, SessionsOptions{})
			if err == nil {
				t.Fatal("RunSessions returned no error")
			}
			if !errors.Is(err, ErrSessionsUsage) {
				t.Errorf("error = %q, want a usage error", err)
			}
		})
	}
}

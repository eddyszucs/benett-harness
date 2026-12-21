package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// seedForkSource writes a closed transcript with the prompts given, each
// followed by an answer, in the working directory given.
func seedForkSource(t *testing.T, store *session.Store, id, workDir string, prompts ...string) {
	t.Helper()

	writer, err := store.Create(id, session.SessionInfo{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: workDir,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, prompt := range prompts {
		if err := writer.Record(session.Event{
			Type:    session.EventUserMessage,
			Message: &session.MessageInfo{Blocks: []string{prompt}},
		}); err != nil {
			t.Fatalf("Record user message: %v", err)
		}
		if err := writer.Record(session.Event{
			Type:    session.EventAssistantMessage,
			Message: &session.MessageInfo{Blocks: []string{"answer to " + prompt}},
		}); err != nil {
			t.Fatalf("Record assistant message: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestRunSessionsFork(t *testing.T) {
	home, work := appTestEnv(t)
	store := sessionsStore(t, home)
	src := "20261122-153000-a3f1"
	seedForkSource(t, store, src, "/work/project", "first prompt", "second prompt")

	t.Run("text output is one line naming source and fork", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunSessions(&out, work, []string{"fork", src}, SessionsOptions{}); err != nil {
			t.Fatalf("RunSessions: %v", err)
		}
		got := out.String()
		if strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") {
			t.Fatalf("output = %q, want exactly one line", got)
		}
		prefix := "forked " + src + " -> "
		if !strings.HasPrefix(got, prefix) {
			t.Fatalf("output = %q, want it to start with %q", got, prefix)
		}
		newID := strings.TrimSuffix(strings.TrimPrefix(got, prefix), "\n")
		if !session.ValidID(newID) {
			t.Fatalf("the fork id = %q, want a valid session id", newID)
		}

		fork, err := store.Open(newID)
		if err != nil {
			t.Fatalf("Open fork: %v", err)
		}
		info := fork.Events[0].Session
		if info == nil || info.ForkedFrom != src || info.ForkedAtUserMessage != 3 {
			t.Errorf("fork start = %+v, want forked_from %s at user message 3 (2 + 1)", info, src)
		}
		if got := len(fork.Messages()); got != 4 {
			t.Errorf("the fork holds %d messages, want the 4 of the full conversation", got)
		}
	})

	t.Run("json reports source, new id and branch point", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunSessions(&out, work, []string{"fork", src, "2"}, SessionsOptions{JSON: true}); err != nil {
			t.Fatalf("RunSessions: %v", err)
		}
		var got struct {
			ForkedFrom    string `json:"forked_from"`
			ID            string `json:"id"`
			AtUserMessage int    `json:"at_user_message"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("the JSON output does not parse: %v\n%s", err, out.String())
		}
		if got.ForkedFrom != src || !session.ValidID(got.ID) || got.AtUserMessage != 2 {
			t.Errorf("result = %+v, want forked_from %s, a valid id and at_user_message 2", got, src)
		}
		fork, err := store.Open(got.ID)
		if err != nil {
			t.Fatalf("Open fork: %v", err)
		}
		if len(fork.Messages()) != 2 {
			t.Errorf("the fork before the second prompt holds %d messages, want the 2 of the first turn", len(fork.Messages()))
		}

		// A fork from the end records the user-message count plus one.
		out.Reset()
		if err := RunSessions(&out, work, []string{"fork", src}, SessionsOptions{JSON: true}); err != nil {
			t.Fatalf("RunSessions end fork: %v", err)
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("the end fork JSON does not parse: %v\n%s", err, out.String())
		}
		if got.AtUserMessage != 3 {
			t.Errorf("the end fork at_user_message = %d, want 3 (count + 1)", got.AtUserMessage)
		}
	})

	t.Run("resolves a session by name", func(t *testing.T) {
		if err := store.Rename(src, "Orders Grid"); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := store.Rename(src, ""); err != nil {
				t.Errorf("Rename clear: %v", err)
			}
		}()

		var out bytes.Buffer
		if err := RunSessions(&out, work, []string{"fork", "orders grid"}, SessionsOptions{JSON: true}); err != nil {
			t.Fatalf("RunSessions fork by name: %v", err)
		}
		var got struct {
			ForkedFrom string `json:"forked_from"`
			ID         string `json:"id"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("the JSON output does not parse: %v\n%s", err, out.String())
		}
		if got.ForkedFrom != src || !session.ValidID(got.ID) {
			t.Errorf("result = %+v, want forked_from %s and a valid id", got, src)
		}
	})

	t.Run("a branch point past the end is an operational error", func(t *testing.T) {
		var out bytes.Buffer
		err := RunSessions(&out, work, []string{"fork", src, "99"}, SessionsOptions{})
		if err == nil {
			t.Fatal("RunSessions returned no error for an index past the last prompt")
		}
		if errors.Is(err, ErrSessionsUsage) {
			t.Errorf("error = %q, want an operational error, not a usage error", err)
		}
		if !strings.Contains(err.Error(), "2 user messages") {
			t.Errorf("error = %q, want it to name the prompt count", err)
		}
	})
}

func TestRunSessionsForkUsageErrors(t *testing.T) {
	_, work := appTestEnv(t)

	for _, tt := range []struct {
		name string
		args []string
	}{
		{name: "fork without a target", args: []string{"fork"}},
		{name: "fork with too many arguments", args: []string{"fork", "a", "b", "c"}},
		{name: "fork with a non-numeric index", args: []string{"fork", "a", "second"}},
		{name: "fork with a zero index", args: []string{"fork", "a", "0"}},
		{name: "fork with a negative index", args: []string{"fork", "a", "-1"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := RunSessions(&out, work, tt.args, SessionsOptions{})
			if err == nil {
				t.Fatal("RunSessions returned no error")
			}
			if !errors.Is(err, ErrSessionsUsage) {
				t.Errorf("error = %q, want a usage error", err)
			}
		})
	}
}

func TestRunRejectsForkWithResume(t *testing.T) {
	_, work := appTestEnv(t)
	resume := "20261122-153000-a3f1"
	fork := "20261122-153001-b2c2"

	var stdout, stderr bytes.Buffer
	err := Run(&stdout, &stderr, Options{WorkDir: work, Resume: &resume, Fork: &fork})
	if err == nil {
		t.Fatal("Run returned no error for --fork together with --resume")
	}
	for _, want := range []string{"--fork", "--resume"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to mention %s", err, want)
		}
	}

	if _, err := Build(Options{WorkDir: work, Resume: &resume, Fork: &fork}); err == nil {
		t.Fatal("Build returned no error for Fork together with Resume")
	}
}

func TestForkWaitsForTheConfigurationProbe(t *testing.T) {
	t.Run("a profile error wins over a named fork", func(t *testing.T) {
		home, work := appTestEnv(t)
		store := sessionsStore(t, home)
		src := "20261122-153000-a3f1"
		seedForkSource(t, store, src, work, "first prompt")

		fork := src
		var stdout, stderr bytes.Buffer
		err := Run(&stdout, &stderr, Options{
			WorkDir: work,
			Profile: "../escape",
			Fork:    &fork,
			Print:   "hi",
		})
		if err == nil {
			t.Fatal("Run returned no error for an invalid profile")
		}
		if !strings.Contains(err.Error(), "invalid profile name") {
			t.Errorf("error = %q, want the profile refusal to win over the fork", err)
		}
		ids, listErr := store.List()
		if listErr != nil {
			t.Fatal(listErr)
		}
		if len(ids) != 1 || ids[0] != src {
			t.Errorf("transcripts after a failed probe = %v, want only the source: no fork was written", ids)
		}
	})

	t.Run("a profile error wins over a bare fork with no sessions", func(t *testing.T) {
		_, work := appTestEnv(t)
		bare := ""
		var stdout, stderr bytes.Buffer
		err := Run(&stdout, &stderr, Options{
			WorkDir: work,
			Profile: "../escape",
			Fork:    &bare,
			Print:   "hi",
		})
		if err == nil {
			t.Fatal("Run returned no error for an invalid profile")
		}
		if !strings.Contains(err.Error(), "invalid profile name") {
			t.Errorf("error = %q, want the configuration error before a missing session", err)
		}
	})
}

func TestPrepareForkSourceResolvesAndRestoresTheWorkDir(t *testing.T) {
	home, _ := appTestEnv(t)
	store := sessionsStore(t, home)
	src := "20261122-153000-a3f1"
	seedForkSource(t, store, src, "/work/orders", "first prompt")
	if err := store.Rename(src, "Orders Grid Refactor"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		ref      string
		workDir  string
		wantID   string
		wantWork string
	}{
		{name: "by name", ref: "orders grid refactor", wantID: src, wantWork: "/work/orders"},
		{name: "by id", ref: src, wantID: src, wantWork: "/work/orders"},
		{name: "bare uses the most recent session", ref: "", wantID: src, wantWork: "/work/orders"},
		{name: "same explicit workdir is accepted", ref: src, workDir: "/work/orders", wantID: src, wantWork: "/work/orders"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref := tt.ref
			opts := Options{Fork: &ref, WorkDir: tt.workDir}
			got, err := prepareForkSource(store, &opts)
			if err != nil {
				t.Fatalf("prepareForkSource: %v", err)
			}
			if got != tt.wantID {
				t.Errorf("source = %q, want %q", got, tt.wantID)
			}
			if ref != tt.wantID {
				t.Errorf("*opts.Fork = %q, want the resolved id %q", ref, tt.wantID)
			}
			if opts.WorkDir != tt.wantWork {
				t.Errorf("opts.WorkDir = %q, want the recorded %q", opts.WorkDir, tt.wantWork)
			}
		})
	}

	t.Run("an unknown name is an error", func(t *testing.T) {
		ref := "no such session"
		opts := Options{Fork: &ref}
		if _, err := prepareForkSource(store, &opts); err == nil {
			t.Fatal("prepareForkSource returned no error for an unknown name")
		}
	})

	t.Run("a different explicit workdir is refused", func(t *testing.T) {
		ref := src
		opts := Options{Fork: &ref, WorkDir: "/work/elsewhere"}
		_, err := prepareForkSource(store, &opts)
		if err == nil {
			t.Fatal("prepareForkSource returned no error for a foreign workdir")
		}
		if !strings.Contains(err.Error(), "belongs to") {
			t.Errorf("error = %q, want it to name the recorded directory", err)
		}
	})
}

// TestRunForkCreatesOnlyTheConversationCopy checks the seam end to end up to
// the session build: a fork passes its config probe, writes a new transcript
// and leaves the source untouched. The run stops at the build's API key check.
func TestRunForkPreparesANewSessionAfterTheProbe(t *testing.T) {
	home, work := appTestEnv(t)
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Errorf("restore the working directory: %v", err)
		}
	})
	store := sessionsStore(t, home)
	src := "20261122-153000-a3f1"
	seedForkSource(t, store, src, work, "first prompt", "second prompt")
	before, err := os.ReadFile(store.Path(src))
	if err != nil {
		t.Fatal(err)
	}

	fork := src
	var stdout, stderr bytes.Buffer
	err = Run(&stdout, &stderr, Options{
		WorkDir: work,
		Model:   "minimax/MiniMax-M3.1-Flash",
		Fork:    &fork,
		Print:   "hi",
	})
	if err == nil {
		t.Fatal("Run returned no error without an API key")
	}
	if !strings.Contains(err.Error(), "MINIMAX_API_KEY") {
		t.Errorf("error = %q, want the run to reach the build and stop at the missing key", err)
	}

	ids, listErr := store.List()
	if listErr != nil {
		t.Fatal(listErr)
	}
	if len(ids) != 2 {
		t.Fatalf("transcripts = %v, want the source and the fork", ids)
	}
	var newID string
	for _, id := range ids {
		if id != src {
			newID = id
		}
	}
	forkTranscript, err := store.Open(newID)
	if err != nil {
		t.Fatalf("Open fork: %v", err)
	}
	info := forkTranscript.Events[0].Session
	if info == nil || info.ForkedFrom != src || info.ForkedAtUserMessage != 3 {
		t.Errorf("fork start = %+v, want forked_from %s at 3", info, src)
	}
	if got := len(forkTranscript.Messages()); got != 4 {
		t.Errorf("the fork holds %d messages, want the 4 of the source", got)
	}

	after, err := os.ReadFile(store.Path(src))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the source transcript changed during the fork run")
	}

	// Keep the imported helpers honest for the compiler when the file is
	// edited: the sessions dir is the user's.
	if got, want := store.Dir(), filepath.Join(home, config.DirName, "sessions"); got != want {
		t.Errorf("store dir = %q, want %q", got, want)
	}
}

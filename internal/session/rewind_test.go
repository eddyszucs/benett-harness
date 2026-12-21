package session

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rewindEvents builds the transcript of two turns with a tool exchange in
// the first one and metadata written after the rewind.
//
//	1 session_start
//	2 user_message "first prompt"
//	3 assistant_message "first answer" (usage 100/10)
//	4 tool_call write_file
//	5 tool_result write_file
//	6 user_message "second prompt"
//	7 assistant_message "second answer" (usage 200/20)
//	8 skill_invocation "review"
//	9 rewind before prompt 2 (targetSeq 5)
//	10 session_metadata name "Keep Name"
func rewindEvents(workDir string) []Event {
	return []Event{
		{Type: EventSessionStart, Seq: 1, Session: &SessionInfo{ID: snapshotTestSession, Model: "test/model", WorkDir: workDir}},
		{Type: EventUserMessage, Seq: 2, Message: &MessageInfo{Blocks: []string{"first prompt"}}},
		{Type: EventAssistantMessage, Seq: 3, Message: &MessageInfo{
			Blocks: []string{"first answer"},
			Usage:  &Usage{Input: 100, Output: 10},
		}},
		{Type: EventToolCall, Seq: 4, Tool: &ToolInfo{ID: "c1", Name: "write_file", Input: map[string]any{"path": "a.txt"}}},
		{Type: EventToolResult, Seq: 5, Tool: &ToolInfo{ID: "c1", Name: "write_file", Output: "wrote a.txt"}},
		{Type: EventUserMessage, Seq: 6, Message: &MessageInfo{Blocks: []string{"second prompt"}}},
		{Type: EventAssistantMessage, Seq: 7, Message: &MessageInfo{
			Blocks: []string{"second answer"},
			Usage:  &Usage{Input: 200, Output: 20},
		}},
		{Type: EventSkillInvocation, Seq: 8, Skill: &SkillInfo{Name: "review"}},
		{Type: EventRewind, Seq: 9, Rewind: &RewindInfo{TargetSeq: 5, TargetUserIndex: 2, Scope: ScopeBoth, RedoCheckpoint: "10"}},
		{Type: EventSessionMetadata, Seq: 10, Metadata: &MetadataInfo{Name: strPtr("Keep Name")}},
	}
}

// eventSeqs returns the sequence numbers of events.
func eventSeqs(events []Event) []int {
	out := make([]int, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Seq)
	}
	return out
}

// TestLiveEventsFold checks the fold of the rewind and redo events on its
// own, including a stale redo that is ignored.
func TestLiveEventsFold(t *testing.T) {
	base := []Event{
		{Type: EventSessionStart, Seq: 1},
		{Type: EventUserMessage, Seq: 2},
		{Type: EventAssistantMessage, Seq: 3},
		{Type: EventUserMessage, Seq: 4},
		{Type: EventAssistantMessage, Seq: 5},
	}
	with := func(extra ...Event) []Event {
		out := make([]Event, len(base))
		copy(out, base)
		return append(out, extra...)
	}

	tests := []struct {
		name   string
		events []Event
		want   []int
	}{
		{
			name:   "no rewind keeps every event",
			events: base,
			want:   []int{1, 2, 3, 4, 5},
		},
		{
			name: "rewind both hides the tail",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, TargetUserIndex: 2, Scope: ScopeBoth}},
			),
			want: []int{1, 2, 3},
		},
		{
			name: "rewind conversation hides the tail",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, TargetUserIndex: 2, Scope: ScopeConversation}},
			),
			want: []int{1, 2, 3},
		},
		{
			name: "rewind code hides nothing",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, TargetUserIndex: 2, Scope: ScopeCode}},
			),
			want: []int{1, 2, 3, 4, 5},
		},
		{
			name: "redo after a rewind restores the tail",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, TargetUserIndex: 2, Scope: ScopeBoth}},
				Event{Type: EventRewindRedo, Seq: 7, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeBoth}},
			),
			want: []int{1, 2, 3, 4, 5},
		},
		{
			name: "redo of a code rewind keeps the conversation",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeCode}},
				Event{Type: EventRewindRedo, Seq: 7, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeCode}},
			),
			want: []int{1, 2, 3, 4, 5},
		},
		{
			name: "a stale redo after a new prompt is ignored",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeBoth}},
				Event{Type: EventUserMessage, Seq: 7, Message: &MessageInfo{Blocks: []string{"new branch"}}},
				Event{Type: EventRewindRedo, Seq: 8, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeBoth}},
			),
			want: []int{1, 2, 3, 7},
		},
		{
			name: "nested rewind hides the branch too",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeBoth}},
				Event{Type: EventUserMessage, Seq: 7, Message: &MessageInfo{Blocks: []string{"new branch"}}},
				Event{Type: EventAssistantMessage, Seq: 8},
				Event{Type: EventRewind, Seq: 9, Rewind: &RewindInfo{TargetSeq: 1, Scope: ScopeBoth}},
			),
			want: []int{1},
		},
		{
			name: "metadata after a rewind survives the fold",
			events: with(
				Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeBoth}},
				Event{Type: EventSessionMetadata, Seq: 7, Metadata: &MetadataInfo{Name: strPtr("Named")}},
			),
			want: []int{1, 2, 3, 7},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := eventSeqs(LiveEvents(tt.events))
			if len(got) != len(tt.want) {
				t.Fatalf("live events = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("live events = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// TestCanRedo checks when a redo is available.
func TestCanRedo(t *testing.T) {
	rewind := Event{Type: EventRewind, Seq: 6, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeBoth, RedoCheckpoint: "6"}}
	redo := Event{Type: EventRewindRedo, Seq: 7, Rewind: &RewindInfo{TargetSeq: 3, Scope: ScopeBoth, RedoCheckpoint: "6"}}

	tests := []struct {
		name   string
		events []Event
		want   bool
	}{
		{name: "no rewind", events: []Event{{Type: EventUserMessage, Seq: 1}}, want: false},
		{name: "after a rewind", events: []Event{{Type: EventUserMessage, Seq: 1}, rewind}, want: true},
		{name: "after a rewind and a new prompt", events: []Event{rewind, {Type: EventUserMessage, Seq: 7}}, want: false},
		{name: "after a rewind and a redo", events: []Event{rewind, redo}, want: false},
		{name: "after a rewind and metadata", events: []Event{rewind, {Type: EventSessionMetadata, Seq: 7}}, want: true},
		{name: "after a rewind and a reopened session", events: []Event{rewind, {Type: EventSessionStart, Seq: 7}}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, ok := CanRedo(tt.events)
			if ok != tt.want {
				t.Fatalf("CanRedo = %v, want %v", ok, tt.want)
			}
			if ok && info.Scope != ScopeBoth {
				t.Errorf("info = %+v, want the scope of the rewind", info)
			}
		})
	}
}

// TestTranscriptProjectionsOverRewind checks Messages, Usage, ContextTokens,
// InvokedSkills, WorkDir and TodoCalls over a folded transcript.
func TestTranscriptProjectionsOverRewind(t *testing.T) {
	events := rewindEvents("/work/project")
	events = append(events, Event{Type: EventRewindRedo, Seq: 11, Rewind: &RewindInfo{TargetSeq: 5, Scope: ScopeBoth}})

	// After the redo the whole conversation is live again.
	all := &Transcript{ID: snapshotTestSession, Events: events}
	if got := len(all.Messages()); got != 5 {
		t.Errorf("messages after redo = %d, want 5", got)
	}
	if usage := all.Usage(); usage.InputTokens != 300 || usage.OutputTokens != 30 {
		t.Errorf("usage after redo = %+v, want 300/30", usage)
	}
	if got := all.ContextTokens(); got != 200 {
		t.Errorf("context after redo = %d, want 200", got)
	}

	// Without the redo the second turn is hidden.
	rewound := &Transcript{ID: snapshotTestSession, Events: events[:len(events)-1]}
	messages := rewound.Messages()
	if len(messages) != 3 {
		t.Fatalf("messages after rewind = %d, want 3 (user, assistant with call, result)", len(messages))
	}
	if !strings.Contains(messages[0].Text(), "first prompt") {
		t.Errorf("first message = %q, want first prompt", messages[0].Text())
	}
	if usage := rewound.Usage(); usage.InputTokens != 100 || usage.OutputTokens != 10 {
		t.Errorf("usage after rewind = %+v, want 100/10", usage)
	}
	if got := rewound.ContextTokens(); got != 100 {
		t.Errorf("context after rewind = %d, want 100", got)
	}
	if got := rewound.WorkDir(); got != "/work/project" {
		t.Errorf("workdir after rewind = %q, want /work/project", got)
	}
	// The skill invocation is after the hidden prompt, so it is hidden too.
	if skills := rewound.InvokedSkills(); len(skills) != 0 {
		t.Errorf("invoked skills = %v, want none after the rewind", skills)
	}
	// The tool call of the live first turn is still there.
	if calls := rewound.TodoCalls("write_file"); len(calls) != 1 {
		t.Errorf("tool calls = %v, want the one call of the live turn", calls)
	}
}

// writeRewindTranscript writes a two-turn transcript and closes it.
func writeRewindTranscript(t *testing.T) (*Store, string, string) {
	t.Helper()
	work := t.TempDir()
	store := NewStore(filepath.Join(t.TempDir(), "sessions"))
	id := snapshotTestSession
	writer, err := store.Create(id, SessionInfo{Model: "test/model", WorkDir: work, Version: "test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, ev := range []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"first prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"first answer"}, Usage: &Usage{Input: 100, Output: 10}}},
		{Type: EventToolCall, Tool: &ToolInfo{ID: "c1", Name: "write_file", Input: map[string]any{"path": "a.txt"}}},
		{Type: EventToolResult, Tool: &ToolInfo{ID: "c1", Name: "write_file", Output: "wrote a.txt"}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"second prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"second answer"}, Usage: &Usage{Input: 200, Output: 20}}},
	} {
		if err := writer.Record(ev); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := writer.Close("completed"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return store, id, work
}

// TestRewindAffectsLibraryForkPointsAndExport checks the projections built
// from the raw stream: the summary, the search, the fork points, the fork
// and the export all follow the live fold.
func TestRewindAffectsLibraryForkPointsAndExport(t *testing.T) {
	store, id, _ := writeRewindTranscript(t)

	if err := store.AppendEvent(id, Event{
		Type:   EventRewind,
		Rewind: &RewindInfo{TargetSeq: 5, TargetUserIndex: 2, Scope: ScopeBoth, RedoCheckpoint: "7"},
	}); err != nil {
		t.Fatalf("AppendEvent rewind: %v", err)
	}
	if err := store.Rename(id, "Keep Name"); err != nil {
		t.Fatalf("Rename: %v", err)
	}

	summary, err := store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if summary.Messages != 2 {
		t.Errorf("messages = %d, want 2 (the hidden turn does not count)", summary.Messages)
	}
	if summary.Title != "first prompt" {
		t.Errorf("title = %q, want first prompt", summary.Title)
	}
	if summary.Name != "Keep Name" {
		t.Errorf("name = %q, want the metadata to survive the rewind", summary.Name)
	}

	matches, err := store.ListSummaries(ListOptions{Query: "second prompt"})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(matches) != 0 {
		t.Errorf("search for a hidden prompt matched %d sessions, want 0", len(matches))
	}
	matches, err = store.ListSummaries(ListOptions{Query: "first prompt"})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(matches) != 1 {
		t.Errorf("search for a live prompt matched %d sessions, want 1", len(matches))
	}
	matches, err = store.ListSummaries(ListOptions{Query: "keep name"})
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(matches) != 1 {
		t.Errorf("search by the name of a rewound session matched %d sessions, want 1", len(matches))
	}

	points, err := store.ForkPoints(id)
	if err != nil {
		t.Fatalf("ForkPoints: %v", err)
	}
	if len(points) != 1 || points[0].Index != 1 || points[0].Text != "first prompt" {
		t.Errorf("fork points = %+v, want only the live first prompt", points)
	}

	exported, err := store.Export(id, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if exported.Source.Name != "Keep Name" {
		t.Errorf("export name = %q, want Keep Name", exported.Source.Name)
	}
	for _, ev := range exported.Events {
		if ev.Type == EventRewind || ev.Type == EventRewindRedo {
			t.Errorf("the export holds a rewind control event: %+v", ev)
		}
		if ev.Message != nil {
			for _, block := range ev.Message.Blocks {
				if strings.Contains(block, "second") {
					t.Errorf("the export holds the hidden event %q", block)
				}
			}
		}
	}

	forkID, err := store.Fork(id, 0)
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	forked, err := store.Open(forkID)
	if err != nil {
		t.Fatalf("Open fork: %v", err)
	}
	if forked.Events[0].Session.ForkedAtUserMessage != 2 {
		t.Errorf("forked at = %d, want 2 (live prompt count + 1)", forked.Events[0].Session.ForkedAtUserMessage)
	}
	for _, msg := range forked.Messages() {
		if strings.Contains(msg.Text(), "second") {
			t.Errorf("the fork holds the hidden turn: %q", msg.Text())
		}
	}

	// The redo is still available after the metadata, and restores the
	// live conversation, the fork points and the search.
	info, ok := CanRedo(mustEvents(t, store, id))
	if !ok {
		t.Fatal("CanRedo = false after the rewind and the metadata")
	}
	if err := store.AppendEvent(id, Event{
		Type:   EventRewindRedo,
		Rewind: &RewindInfo{TargetSeq: info.TargetSeq, Scope: info.Scope, RedoCheckpoint: info.RedoCheckpoint},
	}); err != nil {
		t.Fatalf("AppendEvent redo: %v", err)
	}

	points, err = store.ForkPoints(id)
	if err != nil {
		t.Fatalf("ForkPoints after redo: %v", err)
	}
	if len(points) != 2 {
		t.Errorf("fork points after redo = %d, want 2", len(points))
	}
	summary, err = store.GetSummary(id)
	if err != nil {
		t.Fatalf("GetSummary after redo: %v", err)
	}
	if summary.Messages != 4 || summary.Name != "Keep Name" {
		t.Errorf("summary after redo = %+v, want 4 messages and the name kept", summary)
	}
	matches, err = store.ListSummaries(ListOptions{Query: "second prompt"})
	if err != nil {
		t.Fatalf("ListSummaries after redo: %v", err)
	}
	if len(matches) != 1 {
		t.Errorf("search after redo matched %d sessions, want 1", len(matches))
	}
	exported, err = store.Export(id, ExportOptions{IncludeTools: true})
	if err != nil {
		t.Fatalf("Export after redo: %v", err)
	}
	found := false
	for _, ev := range exported.Events {
		if ev.Message != nil && strings.Contains(ev.Message.Blocks[0], "second prompt") {
			found = true
		}
	}
	if !found {
		t.Error("the export after the redo does not hold the restored prompt")
	}
}

// mustEvents opens a transcript and returns its events.
func mustEvents(t *testing.T, store *Store, id string) []Event {
	t.Helper()
	transcript, err := store.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return transcript.Events
}

// TestAppendEventRefusesALiveSession checks the lock guard of the offline
// append.
func TestAppendEventRefusesALiveSession(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sessions"))
	writer, err := store.Create(snapshotTestSession, SessionInfo{Model: "test/model", WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = writer.Close("test") })

	err = store.AppendEvent(snapshotTestSession, Event{
		Type:   EventRewind,
		Rewind: &RewindInfo{TargetSeq: 0, Scope: ScopeBoth},
	})
	if err == nil {
		t.Fatal("AppendEvent accepted a live session")
	}
	if !strings.Contains(err.Error(), "live") {
		t.Errorf("error = %q, want it to say the session is live", err)
	}
	if err := store.CheckNotLive(snapshotTestSession); err == nil {
		t.Error("CheckNotLive accepted a live session")
	}
}

// TestRewindRedoStampIsWritten checks that the append writes the next
// sequence number and a time.
func TestRewindRedoStampIsWritten(t *testing.T) {
	store, id, _ := writeRewindTranscript(t)
	before := time.Now().UTC().Add(-time.Second)
	if err := store.AppendEvent(id, Event{
		Type:   EventRewind,
		Rewind: &RewindInfo{TargetSeq: 5, TargetUserIndex: 2, Scope: ScopeBoth},
	}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	events := mustEvents(t, store, id)
	last := events[len(events)-1]
	if last.Seq != 9 {
		t.Errorf("seq = %d, want 9 (seven events and the session_end before it)", last.Seq)
	}
	if last.Time.Before(before) {
		t.Errorf("time = %v, want a current timestamp", last.Time)
	}
	if last.Rewind == nil || last.Rewind.Scope != ScopeBoth {
		t.Errorf("rewind payload = %+v, want the scope", last.Rewind)
	}
}

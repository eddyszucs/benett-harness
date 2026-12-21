package session

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// forkSourceID is the identifier of the source transcript of the fork tests.
const forkSourceID = "20261122-153000-a3f1"

// forkSourceInfo is the session metadata of the source transcript.
var forkSourceInfo = SessionInfo{
	Model:   "test/model",
	WorkDir: "/work/project",
	Version: "v0.1.0-dev",
}

// forkSourceEvents is a complete conversation of three user prompts with a
// tool exchange and a compaction in the middle.
func forkSourceEvents() []Event {
	return []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"first prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"answer one"},
			Usage:  &Usage{Input: 100, Output: 20},
		}},
		{Type: EventToolCall, Tool: &ToolInfo{
			ID:    "call-1",
			Name:  "write_file",
			Input: map[string]any{"path": "out.txt", "content": "hello"},
		}},
		{Type: EventToolResult, Tool: &ToolInfo{
			ID:     "call-1",
			Name:   "write_file",
			Output: "wrote out.txt (5 bytes)",
		}},
		{Type: EventCompaction, Compaction: &CompactionInfo{
			Summary:  "the summary",
			Replaced: 3,
			Kept:     0,
			Usage:    &Usage{Input: 80, Output: 10},
		}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"second prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"answer two"},
			Usage:  &Usage{Input: 200, Output: 40},
		}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"third prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{
			Blocks: []string{"answer three"},
			Usage:  &Usage{Input: 300, Output: 60},
		}},
	}
}

// seedForkSource writes the source transcript of the fork tests.
func seedForkSource(t *testing.T, store *Store) string {
	t.Helper()
	seedTranscript(t, store, forkSourceID, forkSourceInfo, forkSourceEvents())
	return forkSourceID
}

// readFileBytes reads a transcript as raw bytes.
func readFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func TestForkAtEveryBoundary(t *testing.T) {
	tests := []struct {
		name         string
		at           int
		wantForkedAt int
		// wantUserMessages is the number of user messages in the fork.
		wantUserMessages int
		// wantEqualSource says the whole conversation is identical to the
		// source (an end fork).
		wantEqualSource bool
	}{
		{name: "before the first prompt copies only the start", at: 1, wantForkedAt: 1, wantUserMessages: 0},
		{name: "before the second prompt keeps the first turn and compaction", at: 2, wantForkedAt: 2, wantUserMessages: 1},
		{name: "before the third prompt keeps two turns", at: 3, wantForkedAt: 3, wantUserMessages: 2},
		{name: "from the end copies the whole session", at: 0, wantForkedAt: 4, wantUserMessages: 3, wantEqualSource: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := testStore(t)
			seedForkSource(t, store)
			before := readFileBytes(t, store.Path(forkSourceID))

			source, err := store.Open(forkSourceID)
			if err != nil {
				t.Fatalf("Open source: %v", err)
			}

			forkID, err := store.Fork(forkSourceID, tt.at)
			if err != nil {
				t.Fatalf("Fork(%d): %v", tt.at, err)
			}
			if forkID == forkSourceID {
				t.Fatal("the fork reused the identifier of the source")
			}
			if !ValidID(forkID) {
				t.Errorf("fork id = %q, want a valid session id", forkID)
			}

			// The source file is untouched, byte for byte.
			after := readFileBytes(t, store.Path(forkSourceID))
			if !bytes.Equal(before, after) {
				t.Errorf("the source transcript changed during the fork:\nbefore: %s\nafter:  %s", before, after)
			}

			fork, err := store.Open(forkID)
			if err != nil {
				t.Fatalf("Open fork: %v", err)
			}
			if fork.Truncated {
				t.Error("the fork transcript is marked truncated")
			}

			// The first event is the fork's own session_start; the events
			// are numbered from 1 with no gaps.
			if len(fork.Events) == 0 {
				t.Fatal("the fork transcript is empty")
			}
			start := fork.Events[0]
			if start.Type != EventSessionStart || start.Seq != 1 || start.Session == nil {
				t.Fatalf("the first event = %+v, want session_start at seq 1", start)
			}
			info := start.Session
			if info.ID != forkID || info.ForkedFrom != forkSourceID {
				t.Errorf("fork info = id %q forked_from %q, want %q from %q", info.ID, info.ForkedFrom, forkID, forkSourceID)
			}
			if info.ForkedAtUserMessage != tt.wantForkedAt {
				t.Errorf("ForkedAtUserMessage = %d, want %d", info.ForkedAtUserMessage, tt.wantForkedAt)
			}
			if info.Model != forkSourceInfo.Model || info.WorkDir != forkSourceInfo.WorkDir || info.Version != forkSourceInfo.Version {
				t.Errorf("fork info = model %q workdir %q version %q, want the source's %q %q %q",
					info.Model, info.WorkDir, info.Version,
					forkSourceInfo.Model, forkSourceInfo.WorkDir, forkSourceInfo.Version)
			}
			if info.Resumed {
				t.Error("the fork's session_start is marked resumed")
			}

			userMessages := 0
			for i, ev := range fork.Events {
				if ev.Seq != i+1 {
					t.Errorf("event %d has seq %d, want %d", i, ev.Seq, i+1)
				}
				switch ev.Type {
				case EventSessionStart:
					if i != 0 {
						t.Errorf("event %d is a second session_start", i)
					}
				case EventSessionEnd:
					t.Errorf("event %d is a session_end copied from the source", i)
				case EventSessionMetadata:
					t.Errorf("event %d is a session_metadata copied from the source", i)
				case EventUserMessage:
					userMessages++
				}
			}
			if userMessages != tt.wantUserMessages {
				t.Errorf("the fork holds %d user messages, want %d", userMessages, tt.wantUserMessages)
			}

			// The conversation of the fork is exactly the prefix of the
			// source conversation, with no dangling tool exchange.
			got := fork.Messages()
			want := source.Messages()
			if tt.wantEqualSource {
				if !reflect.DeepEqual(got, want) {
					t.Errorf("the end fork conversation = %+v, want the source %+v", got, want)
				}
				if fork.Usage() != source.Usage() {
					t.Errorf("the end fork usage = %+v, want the source %+v", fork.Usage(), source.Usage())
				}
			} else {
				if len(got) > len(want) {
					t.Fatalf("the fork conversation has %d messages, more than the source %d", len(got), len(want))
				}
				if !reflect.DeepEqual(got, want[:len(got)]) {
					t.Errorf("the fork conversation = %+v, want the source prefix %+v", got, want[:len(got)])
				}
			}

			// No half tool exchange reaches the rebuild of the fork.
			verifyNoDanglingTools(t, fork)
		})
	}
}

// verifyNoDanglingTools checks that every tool call in the rebuilt
// conversation has its result and the other way around.
func verifyNoDanglingTools(t *testing.T, transcript *Transcript) {
	t.Helper()
	called := map[string]bool{}
	resulted := map[string]bool{}
	for _, msg := range transcript.Messages() {
		for _, block := range msg.Content {
			switch block.Type {
			case "tool_use":
				called[block.ID] = true
			case "tool_result":
				resulted[block.ToolUseID] = true
			}
		}
	}
	for id := range called {
		if !resulted[id] {
			t.Errorf("tool call %q has no result in the fork conversation", id)
		}
	}
	for id := range resulted {
		if !called[id] {
			t.Errorf("tool result %q has no call in the fork conversation", id)
		}
	}
}

func TestForkRejectsBadPoints(t *testing.T) {
	store := testStore(t)
	seedForkSource(t, store)

	tests := []struct {
		name string
		id   string
		at   int
		want string
	}{
		{name: "negative index", id: forkSourceID, at: -1, want: "starts at 1"},
		{name: "past the last user message", id: forkSourceID, at: 4, want: "3 user messages"},
		{name: "missing source", id: "20261122-153001-b2c2", at: 0, want: "no session"},
		{name: "invalid source", id: "../escape", at: 0, want: "invalid session id"},
		{name: "empty source", id: "", at: 0, want: "empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := store.Fork(tt.id, tt.at)
			if err == nil {
				t.Fatal("Fork returned no error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}

	// A refused fork leaves no transcript behind.
	ids, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != forkSourceID {
		t.Errorf("transcripts after refused forks = %v, want only the source", ids)
	}
}

func TestForkStartsWithoutMetadata(t *testing.T) {
	store := testStore(t)
	seedForkSource(t, store)
	if err := store.Rename(forkSourceID, "Orders Grid"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetArchived(forkSourceID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPinned(forkSourceID, true); err != nil {
		t.Fatal(err)
	}

	forkID, err := store.Fork(forkSourceID, 0)
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}

	summary, err := store.GetSummary(forkID)
	if err != nil {
		t.Fatalf("GetSummary(fork): %v", err)
	}
	if summary.Name != "" || summary.Archived || summary.Pinned {
		t.Errorf("fork summary = %+v, want no name, not archived and not pinned", summary)
	}

	// The name still resolves to the source alone: the fork did not
	// inherit it, so the lookup is unambiguous.
	resolved, err := store.FindByNameOrID("Orders Grid")
	if err != nil {
		t.Fatalf("FindByNameOrID: %v", err)
	}
	if resolved != forkSourceID {
		t.Errorf("the name resolved to %q, want the source %q", resolved, forkSourceID)
	}
}

func TestForkDrawsDistinctIDsAndRemembersTheFork(t *testing.T) {
	store := testStore(t)
	seedForkSource(t, store)

	first, err := store.Fork(forkSourceID, 0)
	if err != nil {
		t.Fatalf("first Fork: %v", err)
	}
	second, err := store.Fork(forkSourceID, 0)
	if err != nil {
		t.Fatalf("second Fork: %v", err)
	}
	if first == second {
		t.Fatalf("two forks share the identifier %q", first)
	}

	ids, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 {
		t.Errorf("List() = %v, want the source and two forks", ids)
	}
	if got := store.remembered(); got != second {
		t.Errorf("the remembered session = %q, want the last fork %q", got, second)
	}
	if got, err := store.LatestFor(forkSourceInfo.WorkDir); err != nil || got != second {
		t.Errorf("LatestFor(%q) = %q (err %v), want the last fork %q", forkSourceInfo.WorkDir, got, err, second)
	}
}

func TestForkPointsListsUserMessagesInOrder(t *testing.T) {
	store := testStore(t)
	base := time.Date(2026, 11, 22, 15, 30, 0, 0, time.UTC)
	long := strings.Repeat("z", 100)

	seedTranscript(t, store, forkSourceID, forkSourceInfo, []Event{
		{Type: EventUserMessage, Time: base, Message: &MessageInfo{Blocks: []string{"first prompt", "second block"}}},
		{Type: EventAssistantMessage, Time: base.Add(time.Second), Message: &MessageInfo{Blocks: []string{"answer"}}},
		{Type: EventUserMessage, Time: base.Add(2 * time.Second), Message: &MessageInfo{Blocks: []string{long}}},
		{Type: EventUserMessage, Time: base.Add(3 * time.Second), Message: &MessageInfo{Blocks: []string{"third prompt"}}},
	})

	points, err := store.ForkPoints(forkSourceID)
	if err != nil {
		t.Fatalf("ForkPoints: %v", err)
	}
	if len(points) != 3 {
		t.Fatalf("ForkPoints returned %d points, want 3", len(points))
	}

	wantTexts := []string{"first prompt", strings.Repeat("z", 79) + "…", "third prompt"}
	wantTimes := []time.Time{base, base.Add(2 * time.Second), base.Add(3 * time.Second)}
	source, err := store.Open(forkSourceID)
	if err != nil {
		t.Fatal(err)
	}
	var wantSeqs []int
	for _, ev := range source.Events {
		if ev.Type == EventUserMessage {
			wantSeqs = append(wantSeqs, ev.Seq)
		}
	}
	for i, point := range points {
		if point.Index != i+1 {
			t.Errorf("point %d has index %d, want %d", i, point.Index, i+1)
		}
		if point.Seq != wantSeqs[i] {
			t.Errorf("point %d has seq %d, want %d", i, point.Seq, wantSeqs[i])
		}
		if point.Text != wantTexts[i] {
			t.Errorf("point %d text = %q, want %q", i, point.Text, wantTexts[i])
		}
		if !point.Time.Equal(wantTimes[i]) {
			t.Errorf("point %d time = %v, want the event time %v", i, point.Time, wantTimes[i])
		}
	}

	// Truncation follows the summary title rule: 80 runes with an ellipsis.
	if runes := []rune(points[1].Text); len(runes) != 80 || runes[79] != '…' {
		t.Errorf("the long prompt is %d runes (%q), want 80 ending in an ellipsis", len(runes), points[1].Text)
	}
}

func TestForkPointsWorksOnALiveSession(t *testing.T) {
	store := testStore(t)
	writer, err := store.Create(forkSourceID, forkSourceInfo)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, prompt := range []string{"live one", "live two"} {
		if err := writer.Record(Event{
			Type:    EventUserMessage,
			Message: &MessageInfo{Blocks: []string{prompt}},
		}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	defer func() {
		if err := writer.Close("completed"); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	points, err := store.ForkPoints(forkSourceID)
	if err != nil {
		t.Fatalf("ForkPoints on a live session: %v", err)
	}
	if len(points) != 2 || points[0].Text != "live one" || points[1].Text != "live two" {
		t.Fatalf("points = %+v, want the two live prompts", points)
	}

	// A live source can be forked too: reading it takes no lock.
	forkID, err := store.Fork(forkSourceID, 1)
	if err != nil {
		t.Fatalf("Fork of a live session: %v", err)
	}
	fork, err := store.Open(forkID)
	if err != nil {
		t.Fatalf("Open fork: %v", err)
	}
	if len(fork.Messages()) != 0 {
		t.Errorf("the fork before the first prompt holds %d messages, want none", len(fork.Messages()))
	}
}

func TestForkReadsACrashTruncatedSource(t *testing.T) {
	store := testStore(t)
	seedTranscript(t, store, forkSourceID, forkSourceInfo, []Event{
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"first prompt"}}},
		{Type: EventAssistantMessage, Message: &MessageInfo{Blocks: []string{"answer one"}}},
		{Type: EventUserMessage, Message: &MessageInfo{Blocks: []string{"second prompt"}}},
	})

	// The session died mid-write: a partial line is at the end of the file.
	file, err := os.OpenFile(store.Path(forkSourceID), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"type":"assistant_message","message":{"blo`); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	points, err := store.ForkPoints(forkSourceID)
	if err != nil {
		t.Fatalf("ForkPoints: %v", err)
	}
	if len(points) != 2 || points[0].Text != "first prompt" || points[1].Text != "second prompt" {
		t.Fatalf("points = %+v, want the two complete prompts before the partial line", points)
	}

	forkID, err := store.Fork(forkSourceID, 0)
	if err != nil {
		t.Fatalf("Fork of a truncated source: %v", err)
	}
	fork, err := store.Open(forkID)
	if err != nil {
		t.Fatalf("Open fork: %v", err)
	}
	if fork.Truncated {
		t.Error("the fork inherited the truncated tail of the source")
	}
	if info := fork.Events[0].Session; info == nil || info.ForkedAtUserMessage != 3 {
		t.Errorf("fork start = %+v, want forked_at_user_message 3", info)
	}
	var userMessages int
	for _, ev := range fork.Events {
		if ev.Type == EventUserMessage {
			userMessages++
		}
	}
	if userMessages != 2 {
		t.Errorf("the fork holds %d user messages, want the two readable ones", userMessages)
	}

	// A source whose tail was cut in the middle of a turn is still
	// forkable at an earlier prompt.
	atFirst, err := store.Fork(forkSourceID, 1)
	if err != nil {
		t.Fatalf("Fork at the first prompt: %v", err)
	}
	fork, err = store.Open(atFirst)
	if err != nil {
		t.Fatalf("Open fork at first: %v", err)
	}
	if len(fork.Messages()) != 0 {
		t.Errorf("the fork before the first prompt holds %d messages, want none", len(fork.Messages()))
	}
}

func TestForkPointsRejectsBadIDs(t *testing.T) {
	store := testStore(t)
	for _, id := range []string{"", "../escape", "20261122-153000-a3f1"} {
		if _, err := store.ForkPoints(id); err == nil {
			t.Errorf("ForkPoints(%q) returned no error", id)
		}
	}
}

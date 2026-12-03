package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The prompt remembers what was sent, so the user asks for the same
// thing again without typing it twice.
func TestThePromptRemembersWhatWasSent(t *testing.T) {
	m := newTestModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("list the files")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if len(m.input.history) != 1 {
		t.Fatalf("the history holds %d entries, want the prompt that was sent", len(m.input.history))
	}
	if m.input.history[0] != "list the files" {
		t.Fatalf("the history holds %q, want the prompt that was sent", m.input.history[0])
	}
}

// An empty prompt is not remembered: the history holds requests, not
// the absence of one.
func TestTheEmptyPromptIsNotRemembered(t *testing.T) {
	in := newInputArea(80, newTheme())

	in.pushHistory("")

	if len(in.history) != 0 {
		t.Fatalf("the history holds %v, want none", in.history)
	}
}

// The history is walked with the arrow keys: up goes back, down goes
// forward, and the newest prompt is followed by an empty prompt.
func TestThePromptWalksTheHistory(t *testing.T) {
	cases := []struct {
		name string
		keys []string
		want string
	}{
		{
			name: "up recalls the last prompt",
			keys: []string{"up"},
			want: "the second prompt",
		},
		{
			name: "up goes further back",
			keys: []string{"up", "up"},
			want: "the first prompt",
		},
		{
			name: "up stops at the oldest prompt",
			keys: []string{"up", "up", "up"},
			want: "the first prompt",
		},
		{
			name: "down returns to the newest prompt",
			keys: []string{"up", "up", "down"},
			want: "the second prompt",
		},
		{
			name: "down empties the prompt",
			keys: []string{"up", "down"},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := newInputArea(80, newTheme())
			in.pushHistory("the first prompt")
			in.pushHistory("the second prompt")

			for _, key := range tc.keys {
				switch key {
				case "up":
					in.historyPrev()
				case "down":
					in.historyNext()
				}
			}

			if got := in.value(); got != tc.want {
				t.Fatalf("the prompt holds %q, want %q", got, tc.want)
			}
		})
	}
}

// The keys of the session walk the history while the prompt is empty, and
// a prompt that is being written keeps its text: the arrow key belongs to
// the request that is being written.
//
// The cursor is what tells the two apart, and it is the reason the three
// tests below stand next to each other.
func TestTheHistoryIsWalkedWhileThePromptIsEmpty(t *testing.T) {
	cases := []struct {
		name  string
		typed string
		want  string
	}{
		{
			name:  "an empty prompt recalls the last request",
			typed: "",
			want:  "the first prompt",
		},
		{
			name:  "a prompt with text keeps its text",
			typed: "half written",
			want:  "half written",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.input.pushHistory("the first prompt")

			if tc.typed != "" {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.typed)})
			}

			m.Update(tea.KeyMsg{Type: tea.KeyUp})

			if got := m.input.value(); got != tc.want {
				t.Fatalf("the prompt holds %q, want %q", got, tc.want)
			}
		})
	}
}

// The history of the session is walked with the arrow keys: up goes back,
// down goes forward. The walk has to go on, otherwise the user can only
// see the newest request and never the one before it.
func TestTheHistoryOfAnEmptyPromptIsWalked(t *testing.T) {
	cases := []struct {
		name string
		keys []tea.KeyType
		want string
	}{
		{
			name: "up recalls the previous request",
			keys: []tea.KeyType{tea.KeyUp},
			want: "the second prompt",
		},
		{
			name: "up goes further back",
			keys: []tea.KeyType{tea.KeyUp, tea.KeyUp},
			want: "the first prompt",
		},
		{
			name: "down comes back",
			keys: []tea.KeyType{tea.KeyUp, tea.KeyUp, tea.KeyDown},
			want: "the second prompt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.input.pushHistory("the first prompt")
			m.input.pushHistory("the second prompt")

			for _, key := range tc.keys {
				m.Update(tea.KeyMsg{Type: key})
			}

			if got := m.input.value(); got != tc.want {
				t.Fatalf("the prompt holds %q, want %q", got, tc.want)
			}
		})
	}
}

// A prompt whose cursor sits at the start belongs to the history: the
// arrow key recalls the previous request. The user does not have to clear
// the prompt to walk back through the history.
func TestTheHistoryIsRecalledWhenTheCursorIsAtTheStart(t *testing.T) {
	m := newTestModel(t)
	m.input.pushHistory("the first prompt")

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a request")})
	m.Update(tea.KeyMsg{Type: tea.KeyHome})

	if !m.input.cursorAtStart() {
		t.Fatal("the cursor is not at the start of the prompt")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyUp})

	if got := m.input.value(); got != "the first prompt" {
		t.Fatalf("the prompt holds %q, want the recalled request", got)
	}
}

// A prompt that is written in the middle belongs to the text area: the
// arrow key moves the cursor and recalls nothing. A request that is being
// written must not be thrown away by a key that moves the cursor.
func TestTheArrowKeyOfARequestThatIsBeingWrittenRecallsNothing(t *testing.T) {
	cases := []struct {
		name       string
		keys       []tea.KeyMsg
		want       string
		lineBefore int
		lineAfter  int
		wantStart  bool
	}{
		{
			name:       "a prompt of one line keeps its text",
			keys:       []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("half written")}},
			want:       "half written",
			lineBefore: 0,
			lineAfter:  0,
			wantStart:  false,
		},
		{
			name: "a prompt of two lines moves the cursor up",
			keys: []tea.KeyMsg{
				{Type: tea.KeyRunes, Runes: []rune("the first line")},
				{Type: tea.KeyCtrlJ},
				{Type: tea.KeyRunes, Runes: []rune("the second line")},
			},
			want:       "the first line\nthe second line",
			lineBefore: 1,
			lineAfter:  0,
			wantStart:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.input.pushHistory("the first prompt")

			for _, key := range tc.keys {
				m.Update(key)
			}

			if got := m.input.value(); got != tc.want {
				t.Fatalf("the prompt holds %q, want %q", got, tc.want)
			}
			if line := m.input.ta.Line(); line != tc.lineBefore {
				t.Fatalf("the cursor is on line %d, want line %d", line, tc.lineBefore)
			}

			m.Update(tea.KeyMsg{Type: tea.KeyUp})

			if got := m.input.value(); got != tc.want {
				t.Fatalf("the prompt holds %q after the arrow key, want %q", got, tc.want)
			}
			if line := m.input.ta.Line(); line != tc.lineAfter {
				t.Fatalf("the cursor is on line %d after the arrow key, want line %d", line, tc.lineAfter)
			}
			if m.input.cursorAtStart() != tc.wantStart {
				t.Fatalf("the cursor is at the start = %v, want %v", m.input.cursorAtStart(), tc.wantStart)
			}
		})
	}
}

// A request is rarely one line, so the prompt takes a newline without
// sending anything.
func TestThePromptTakesAMultiLineRequest(t *testing.T) {
	cases := []struct {
		name string
		key  tea.KeyMsg
	}{
		{
			name: "ctrl+j",
			key:  tea.KeyMsg{Type: tea.KeyCtrlJ},
		},
		{
			name: "alt+enter",
			key:  tea.KeyMsg{Type: tea.KeyEnter, Alt: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)

			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("the first line")})
			m.Update(tc.key)
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("the second line")})

			if got := m.input.value(); got != "the first line\nthe second line" {
				t.Fatalf("the prompt holds %q, want the two lines", got)
			}
			if h := m.input.height(); h != 2 {
				t.Fatalf("the prompt is %d rows tall, want two", h)
			}
			if m.running {
				t.Error("the newline started a run")
			}
		})
	}
}

// The prompt sends what it holds. An empty prompt sends nothing: the
// session must not ask the model a question the user did not ask.
func TestThePromptSendsTheRequest(t *testing.T) {
	cases := []struct {
		name       string
		typed      string
		wantRun    bool
		wantInConv string
	}{
		{
			name:    "an empty prompt sends nothing",
			typed:   "",
			wantRun: false,
		},
		{
			name:    "a prompt of spaces sends nothing",
			typed:   "   ",
			wantRun: false,
		},
		{
			name:       "a request starts a run",
			typed:      "list the files",
			wantRun:    true,
			wantInConv: "list the files",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)

			if tc.typed != "" {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.typed)})
			}
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})

			if m.running != tc.wantRun {
				t.Fatalf("running = %v, want %v", m.running, tc.wantRun)
			}

			if !tc.wantRun {
				if len(m.conv.entries) != 0 {
					t.Fatalf("the conversation holds %d entries, want none", len(m.conv.entries))
				}
				return
			}

			if got := m.input.value(); got != "" {
				t.Fatalf("the prompt still holds %q after the send", got)
			}
			if lines := conversationLines(m); !strings.Contains(lines, tc.wantInConv) {
				t.Fatalf("the conversation does not show the request:\n%s", lines)
			}
		})
	}
}

// One request at a time: the loop keeps a single conversation, so a
// request that arrives while the run goes stays in the prompt.
func TestASecondRequestIsRefusedWhileTheRunGoes(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("another request")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if got := m.input.value(); got != "another request" {
		t.Errorf("the prompt holds %q, want the refused request to stay in the prompt", got)
	}
	if len(m.input.history) != 0 {
		t.Errorf("the history holds %v, want the refused request to be forgotten", m.input.history)
	}
}

// ctrl+d quits the session when the prompt is empty, and does nothing
// when the user is writing: a half written request is not worth a lost
// session.
func TestTheEmptyPromptQuitsOnCtrlD(t *testing.T) {
	cases := []struct {
		name     string
		typed    string
		wantQuit bool
	}{
		{
			name:     "an empty prompt quits",
			typed:    "",
			wantQuit: true,
		},
		{
			name:     "a prompt with text does not quit",
			typed:    "half written",
			wantQuit: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)

			if tc.typed != "" {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.typed)})
			}

			_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})

			quit := cmd != nil && isQuit(cmd())
			if quit != tc.wantQuit {
				t.Fatalf("the session quit = %v, want %v", quit, tc.wantQuit)
			}
		})
	}
}

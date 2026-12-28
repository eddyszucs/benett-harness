package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// pasteKey builds a bracketed-paste key message, the shape Bubble Tea
// sends for text pasted between the paste markers.
func pasteKey(text string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true}
}

// TestAShortPasteIsFullyVisible checks that scrolling the viewport to the
// cursor never hides lines that fit in the composer: a four-line paste into
// the eight-row prompt shows every line.
func TestAShortPasteIsFullyVisible(t *testing.T) {
	m := newTestModel(t)
	pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hi ")})
	_ = m.View()

	m.Update(pasteKey("line one\nline two\nline three\n"))
	view := m.View()

	for _, want := range []string{"hi line one", "line two", "line three"} {
		if !strings.Contains(view, want) {
			t.Errorf("the view does not show %q:\n%s", want, view)
		}
	}
}

// TestPastedTextIsInsertedLiterally pins the paste fast-path: every line of
// a paste lands in the prompt as text, a newline never sends, and the
// composer keeps the text verbatim (a leading or trailing newline is not
// treated as a command).
func TestPastedTextIsInsertedLiterally(t *testing.T) {
	cases := []struct {
		name   string
		before string
		paste  string
		want   string
	}{
		{
			name:   "a newline in the middle opens a second line",
			before: "first line",
			paste:  "\nsecond line",
			want:   "first line\nsecond line",
		},
		{
			name:  "a leading newline stays in the prompt",
			paste: "\nstarts with a newline",
			want:  "\nstarts with a newline",
		},
		{
			name:  "a trailing newline stays in the prompt",
			paste: "ends with a newline\n",
			want:  "ends with a newline\n",
		},
		{
			name:  "a paste of a single newline is a blank line",
			paste: "\n",
			want:  "\n",
		},
		{
			name:  "CRLF becomes one newline",
			paste: "a\r\nb",
			want:  "a\nb",
		},
		{
			name:  "a lone CR becomes a newline",
			paste: "a\rb",
			want:  "a\nb",
		},
		{
			name:  "a trailing CR becomes a newline",
			paste: "a\r",
			want:  "a\n",
		},
		{
			name:  "a tab is kept as whitespace",
			paste: "a\tb",
			want:  "a    b",
		},
		{
			name:  "ctrl+c inside a paste is dropped, not a quit",
			paste: "a\x03b",
			want:  "ab",
		},
		{
			name:  "a paste that looks like a command is only text",
			paste: "/help\n?",
			want:  "/help\n?",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			if tc.before != "" {
				pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.before)})
			}

			_, cmd := m.Update(pasteKey(tc.paste))

			if got := m.input.ta.Value(); got != tc.want {
				t.Fatalf("prompt = %q, want %q", got, tc.want)
			}
			if m.running {
				t.Error("the paste started a run")
			}
			if len(m.conv.entries) != 0 {
				t.Errorf("the paste added %d conversation entries, want none", len(m.conv.entries))
			}
			if len(m.input.history) != 0 {
				t.Errorf("the paste pushed %v to the history, want nothing", m.input.history)
			}
			if cmd != nil && isQuit(cmd()) {
				t.Error("the paste quit the session")
			}
		})
	}
}

// TestAPasteWithNewlinesDoesNotSubmitButEnterDoes pins the end-to-end
// multi-line paste: the paste stays in the prompt until the user presses
// Enter themselves.
func TestAPasteWithNewlinesDoesNotSubmitButEnterDoes(t *testing.T) {
	m := newTestModel(t)

	m.Update(pasteKey("line one\nline two\nline three"))

	if m.running {
		t.Fatal("the multi-line paste submitted the prompt")
	}
	if got := m.input.ta.Value(); got != "line one\nline two\nline three" {
		t.Fatalf("prompt = %q, want the three pasted lines", got)
	}

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running {
		t.Fatal("Enter did not submit the pasted prompt")
	}
	if cmd == nil {
		t.Error("Enter returned no command to start the run")
	}
	if len(m.input.history) != 1 || m.input.history[0] != "line one\nline two\nline three" {
		t.Errorf("history = %v, want the pasted prompt", m.input.history)
	}
}

// TestKeyRunesWithCarriageReturnsKeepsTheLines checks the non-paste rune
// path too: a rune message carrying CRLF or a lone CR must turn into
// newlines instead of being merged into one line.
func TestKeyRunesWithCarriageReturnsKeepsTheLines(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{name: "CRLF", text: "a\r\nb", want: "a\nb"},
		{name: "lone CR", text: "a\rb", want: "a\nb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tc.text)})
			if got := m.input.ta.Value(); got != tc.want {
				t.Fatalf("prompt = %q, want %q", got, tc.want)
			}
			if m.running {
				t.Error("the rune message submitted the prompt")
			}
		})
	}
}

// TestPastedTextStaysInThePromptDuringARun checks that the paste fast-path
// does not consult the running guard: the user may paste the next request
// while the current one finishes.
func TestPastedTextStaysInThePromptDuringARun(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.conv.addUser("the running request")

	m.Update(pasteKey("the next\nrequest"))

	if got := m.input.ta.Value(); got != "the next\nrequest" {
		t.Fatalf("prompt = %q, want the pasted text kept during the run", got)
	}
	if len(m.conv.entries) != 1 {
		t.Errorf("the paste added conversation entries: %d", len(m.conv.entries))
	}
}

// TestVimPasteInsertsOnlyInInsertMode pins the vim split of the paste
// fast-path: insert mode takes the text, normal and visual mode drop it
// like any other non-command key.
func TestVimPasteInsertsOnlyInInsertMode(t *testing.T) {
	t.Run("insert mode inserts", func(t *testing.T) {
		m := vimTestModel(t)
		m.Update(pasteKey("one\ntwo"))
		if got := m.input.ta.Value(); got != "one\ntwo" {
			t.Fatalf("prompt = %q, want the pasted text", got)
		}
		if m.input.mode != vimInsert {
			t.Errorf("mode = %v, want insert", m.input.mode)
		}
	})

	t.Run("pasted j does not trigger the jj escape", func(t *testing.T) {
		m := vimTestModel(t)
		m.Update(pasteKey("j"))
		m.Update(pasteKey("j"))
		if m.input.mode != vimInsert {
			t.Fatalf("mode = %v, want insert (a pasted j is text, not an escape)", m.input.mode)
		}
		if got := m.input.ta.Value(); got != "jj" {
			t.Fatalf("prompt = %q, want both pasted j", got)
		}
	})

	t.Run("normal mode drops the paste", func(t *testing.T) {
		m := vimSetup(t, "abc", 0)
		m.Update(pasteKey("xyz"))
		if got := m.input.ta.Value(); got != "abc" {
			t.Fatalf("prompt = %q, want the paste dropped in normal mode", got)
		}
		if m.input.mode != vimNormal {
			t.Errorf("mode = %v, want normal", m.input.mode)
		}
	})

	t.Run("normal mode on an empty prompt does not open help", func(t *testing.T) {
		m := vimTestModel(t)
		vimEscape(m)
		m.Update(pasteKey("?"))
		if m.help {
			t.Fatal("a paste in normal mode opened the help")
		}
		if got := m.input.ta.Value(); got != "" {
			t.Fatalf("prompt = %q, want nothing inserted in normal mode", got)
		}
	})
}

// TestPasteDoesNotAcceptTheAtCompletion checks that an open @-completion
// leaves a paste alone: the text is inserted as typed, the candidate is
// not chosen, and the list refreshes from the new text.
func TestPasteDoesNotAcceptTheAtCompletion(t *testing.T) {
	m := newAttachModel(t, []string{"src/auth.ts"})
	typePrompt(m, "@auth")
	if !m.completionActive() {
		t.Fatal("the completion is not open for @auth")
	}

	m.Update(pasteKey(" more\nline"))

	if got := m.input.ta.Value(); got != "@auth more\nline" {
		t.Fatalf("prompt = %q, want the pasted text untouched", got)
	}
	if strings.Contains(m.input.ta.Value(), "@src/auth.ts") {
		t.Error("the paste accepted the completion candidate")
	}
	if m.running {
		t.Error("the paste started a run")
	}
}

// TestPasteIsNotCappedByTheComposerHeight checks that the prompt's eight
// row display cap does not truncate what was pasted: every line is kept
// and the view follows the cursor to the end.
func TestPasteIsNotCappedByTheComposerHeight(t *testing.T) {
	m := newTestModel(t)
	var lines []string
	for i := 1; i <= 12; i++ {
		lines = append(lines, "pasted line "+string(rune('0'+i/10))+string(rune('0'+i%10)))
	}
	text := strings.Join(lines, "\n")

	m.Update(pasteKey(text))

	if got := m.input.ta.Value(); got != text {
		t.Fatalf("prompt holds %d bytes, want the whole %d-byte paste", len(got), len(text))
	}
	if count := m.input.ta.LineCount(); count != 12 {
		t.Errorf("line count = %d, want 12", count)
	}
	if h := m.input.height(); h != maxInputHeight {
		t.Errorf("prompt height = %d, want the cap %d", h, maxInputHeight)
	}
	view := m.View()
	if !strings.Contains(view, "pasted line 12") {
		t.Errorf("the view does not follow the cursor to the last pasted line:\n%s", view)
	}
}

// TestPasteDoesNotAnswerTheApprovalModal checks the modal-first rule: the
// bracketed form of a paste never matches the y/s/a/n answers, so a pasted
// "y" leaves the question open.
func TestPasteDoesNotAnswerTheApprovalModal(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	respond := make(chan approvalResponse, 1)
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
		respond: respond,
	})
	if m.approval == nil {
		t.Fatal("the approval modal did not open")
	}

	m.Update(pasteKey("y"))

	if m.approval == nil {
		t.Fatal("a pasted y answered the approval")
	}
	select {
	case resp := <-respond:
		t.Fatalf("the approval received %+v, want no answer", resp)
	default:
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.approval != nil {
		t.Fatal("a typed n did not answer the approval")
	}
}

// TestPasteIntoConnectKeyStripsLineBreaksAndSpaces checks that a pasted
// API key with a line break or a space reaches the masked input as one
// token and never saves early.
func TestPasteIntoConnectKeyStripsLineBreaksAndSpaces(t *testing.T) {
	var savedKey string
	saveCalls := 0
	m := featureModel(t, Options{
		Providers: sampleProviders,
		Connect: func(providerName, key string) error {
			saveCalls++
			savedKey = key
			return nil
		},
	})
	enterCommand(t, m, "/connect")
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.connect == nil || !m.connect.entering {
		t.Fatal("enter did not open the key input")
	}

	m.Update(pasteKey("sk-abc\r\ndef ghi"))

	if got := string(m.connect.key); got != "sk-abcdefghi" {
		t.Fatalf("stored key = %q, want the newline and space stripped", got)
	}
	if saveCalls != 0 {
		t.Fatalf("the paste saved the key early (%d calls)", saveCalls)
	}
	if m.connect == nil || !m.connect.entering {
		t.Fatal("the paste closed the key input")
	}

	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if saveCalls != 1 || savedKey != "sk-abcdefghi" {
		t.Fatalf("Connect(%q) calls=%d, want the stripped key saved once", savedKey, saveCalls)
	}
}

// TestPasteIntoSessionsFilterAndRenameStripsLineBreaks checks that the
// single-line fields of the session picker drop the newline of a paste and
// do not treat it as Enter.
func TestPasteIntoSessionsFilterAndRenameStripsLineBreaks(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	m := newSessionsTestModel(t, store)
	openSessionsModal(t, m, "/sessions")
	if m.sessions == nil {
		t.Fatal("the picker did not open")
	}

	m.Update(pasteKey("flaky\n test"))
	if got := m.sessions.query; got != "flaky test" {
		t.Errorf("filter query = %q, want the newline stripped and the space kept", got)
	}
	if m.sessions == nil || m.sessions.mode != sessionsList {
		t.Fatal("the paste left the picker or changed its mode")
	}

	pressKey(m, tea.KeyMsg{Type: tea.KeyCtrlR})
	if m.sessions.mode != sessionsRename {
		t.Fatal("ctrl+r did not open the rename input")
	}
	m.Update(pasteKey("new\nname"))
	if got := m.sessions.renameBuf; got != "newname" {
		t.Errorf("rename buffer = %q, want the newline stripped", got)
	}
	if m.sessions.mode != sessionsRename {
		t.Errorf("mode = %v after the paste, want rename", m.sessions.mode)
	}
}

// TestPasteIntoExportPathStripsLineBreaks checks the path field of the
// export dialog: a pasted newline is dropped, not an Enter.
func TestPasteIntoExportPathStripsLineBreaks(t *testing.T) {
	store := tuiSessionStore(t)
	seedExportTUISession(t, store, exportTUISource)
	m := newSessionsTestModel(t, store)
	openExportModal(t, m, "/export")
	if m.export == nil {
		t.Fatal("the export dialog did not open")
	}
	pressKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	if !m.export.editingPath {
		t.Fatal("f did not open the path field")
	}

	m.Update(pasteKey("out/report\n.md"))

	if got := m.export.pathBuf; got != "out/report.md" {
		t.Fatalf("path = %q, want the newline stripped", got)
	}
	if !m.export.editingPath {
		t.Error("the paste submitted the path field")
	}
}

// TestPasteIntoAgentsSteerStripsLineBreaks checks the single-line steer
// input of the agent peek view.
func TestPasteIntoAgentsSteerStripsLineBreaks(t *testing.T) {
	m := openAgentsModal(t, []AgentView{
		{ID: "agent-1", Agent: "tests", Brief: "run the suite", State: "working"},
	})
	pressKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.agents.peek {
		t.Fatal("enter did not open the peek view")
	}
	steered := ""
	m.steerAgentFn = func(handle, message string) error {
		steered = message
		return nil
	}

	m.Update(pasteKey("check\nthe logs"))

	if got := m.agents.input; got != "checkthe logs" {
		t.Fatalf("steer input = %q, want the newline stripped", got)
	}
	if steered != "" {
		t.Fatalf("the paste sent steer %q early", steered)
	}
	if !m.agents.peek {
		t.Error("the paste left the peek view")
	}
}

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

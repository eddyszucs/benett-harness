package memory

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// testStore returns a store in a temporary directory.
func testStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(t.TempDir())
}

func TestProjectKeyIsStableAndDistinct(t *testing.T) {
	a := filepath.Join(t.TempDir(), "api")
	b := filepath.Join(t.TempDir(), "api")
	if err := os.MkdirAll(a, 0o755); err != nil {
		t.Fatalf("mkdir a: %v", err)
	}
	if err := os.MkdirAll(b, 0o755); err != nil {
		t.Fatalf("mkdir b: %v", err)
	}

	keyA := ProjectKey(a)
	if again := ProjectKey(a); keyA != again {
		t.Errorf("ProjectKey is not stable: %q vs %q", keyA, again)
	}
	keyB := ProjectKey(b)
	if keyA == keyB {
		t.Errorf("two directories with the same base name share the key %q", keyA)
	}
	for _, key := range []string{keyA, keyB} {
		if !strings.HasPrefix(key, "api-") {
			t.Errorf("key = %q, want the sanitized base name first", key)
		}
		if strings.ContainsAny(key, `/\:`) {
			t.Errorf("key = %q, want no path or volume separator", key)
		}
	}

	// A messy base name is sanitized.
	messy := filepath.Join(t.TempDir(), "My Project (2)!")
	key := ProjectKey(messy)
	if !strings.HasPrefix(key, "my-project-2-") {
		t.Errorf("key of a messy name = %q, want it sanitized", key)
	}

	// A relative spelling and a dotted one of the same directory agree.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if got, want := ProjectKey(filepath.Join(cwd, ".")), ProjectKey(cwd); got != want {
		t.Errorf("a dotted path has the key %q, want %q", got, want)
	}
}

func TestProjectKeyResolvesASymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if got, want := ProjectKey(link), ProjectKey(real); got != want {
		t.Errorf("the symlink has the key %q, want the key of the target %q", got, want)
	}
}

func TestPathsArePerProjectAndPerAgent(t *testing.T) {
	store := NewStore("/mem")
	if got, want := store.Path("proj-abc123"), filepath.Join("/mem", "proj-abc123.md"); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
	main := store.Path("proj-abc123")
	agent := store.AgentPath("proj-abc123", "researcher")
	if agent == main {
		t.Fatalf("an agent shares the main file %q", main)
	}
	if !strings.HasPrefix(filepath.Base(agent), "proj-abc123--researcher") {
		t.Errorf("agent path = %q, want <key>--<agent>.md", agent)
	}

	// A name that needed sanitizing keeps a hash so it cannot collide
	// with another agent's file.
	plain := store.AgentPath("key", "researcher")
	upper := store.AgentPath("key", "Researcher")
	if plain == upper {
		t.Errorf("two agents with different names share %q", plain)
	}
	// A traversal attempt cannot escape the store.
	evil := store.AgentPath("key", "../../etc/passwd")
	if filepath.Dir(evil) != filepath.Clean("/mem") {
		t.Errorf("agent path escaped the store: %q", evil)
	}
}

func TestReadAndWipe(t *testing.T) {
	store := testStore(t)
	if _, ok, err := store.Read("missing-000000"); err != nil || ok {
		t.Fatalf("Read on a missing file = ok %v, err %v; want false, nil", ok, err)
	}
	if err := store.Wipe("missing-000000"); err != nil {
		t.Errorf("Wipe of a missing file: %v", err)
	}

	if err := store.WriteSection("proj-abc123", "Preferences", "No emojis in commit messages.", false); err != nil {
		t.Fatalf("WriteSection: %v", err)
	}
	text, ok, err := store.Read("proj-abc123")
	if err != nil || !ok {
		t.Fatalf("Read = ok %v, err %v; want true, nil", ok, err)
	}
	if !strings.Contains(text, "## Preferences") || !strings.Contains(text, "No emojis") {
		t.Errorf("file = %q", text)
	}

	if err := store.Wipe("proj-abc123"); err != nil {
		t.Fatalf("Wipe: %v", err)
	}
	if _, ok, _ := store.Read("proj-abc123"); ok {
		t.Error("the file still exists after Wipe")
	}
}

func TestWriteSectionUpserts(t *testing.T) {
	cases := []struct {
		name    string
		initial string
		heading string
		text    string
		replace bool
		want    string
		absent  string
	}{
		{
			name:    "a new file gets a section",
			heading: "Preferences",
			text:    "No emojis.",
			want:    "## Preferences\n\nNo emojis.\n",
		},
		{
			name:    "a new heading is appended at the end",
			initial: "## Preferences\n\nNo emojis.\n",
			heading: "Tests",
			text:    "Run go test ./...",
			want:    "No emojis.",
			absent:  "",
		},
		{
			name:    "append adds a paragraph to the section",
			initial: "## Preferences\n\nNo emojis.\n\n## Other\n\nKeep me.\n",
			heading: "Preferences",
			text:    "English only.",
			replace: false,
			want:    "English only.",
		},
		{
			name:    "replace rewrites the section",
			initial: "## Preferences\n\nNo emojis.\n\n## Other\n\nKeep me.\n",
			heading: "Preferences",
			text:    "Tabs for indentation.",
			replace: true,
			want:    "Tabs for indentation.",
			absent:  "No emojis.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testStore(t)
			path := store.Path("proj-abc123")
			if tc.initial != "" {
				if err := os.MkdirAll(store.Dir, 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				if err := os.WriteFile(path, []byte(tc.initial), 0o600); err != nil {
					t.Fatalf("write initial: %v", err)
				}
			}
			if err := store.WriteSection("proj-abc123", tc.heading, tc.text, tc.replace); err != nil {
				t.Fatalf("WriteSection: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			got := string(data)
			for _, want := range []string{
				"## " + tc.heading,
				tc.want,
			} {
				if !strings.Contains(got, want) {
					t.Errorf("file %q does not contain %q", got, want)
				}
			}
			if tc.absent != "" && strings.Contains(got, tc.absent) {
				t.Errorf("file %q still contains %q", got, tc.absent)
			}
			if tc.initial != "" && tc.heading != "Preferences" {
				if !strings.Contains(got, "## Preferences") || !strings.Contains(got, "No emojis.") {
					t.Errorf("an earlier section was lost: %q", got)
				}
			}
			if strings.Contains(tc.initial, "## Other") && !strings.Contains(got, "Keep me.") {
				t.Errorf("another section was lost: %q", got)
			}

			// The two appends must both be present and separated.
			if !tc.replace && tc.name == "append adds a paragraph to the section" {
				if !strings.Contains(got, "No emojis.") || !strings.Contains(got, "\n\nEnglish only.") {
					t.Errorf("the append did not add a new paragraph: %q", got)
				}
			}
		})
	}
}

func TestWriteSectionRedactsAndValidates(t *testing.T) {
	store := testStore(t)
	secret := "sk-ant-api03-" + strings.Repeat("a", 24)
	if err := store.WriteSection("proj-abc123", "Note", "the key is "+secret, false); err != nil {
		t.Fatalf("WriteSection: %v", err)
	}
	text, _, _ := store.Read("proj-abc123")
	if strings.Contains(text, secret) {
		t.Errorf("the secret reached the memory file: %q", text)
	}
	if !strings.Contains(text, "[REDACTED]") {
		t.Errorf("the redaction marker is missing: %q", text)
	}

	bad := []struct {
		name    string
		heading string
		text    string
	}{
		{name: "empty heading", heading: " ", text: "note"},
		{name: "multi-line heading", heading: "one\ntwo", text: "note"},
		{name: "control in heading", heading: "bad\x01heading", text: "note"},
		{name: "heading too long", heading: strings.Repeat("h", MaxHeadingRunes+1), text: "note"},
		{name: "empty text", heading: "Note", text: " \n "},
		{name: "NUL in text", heading: "Note", text: "a\x00b"},
		{name: "escape in text", heading: "Note", text: "a\x1b[31mb"},
		{name: "bad key", heading: "Note", text: "note"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			key := "proj-abc123"
			if tc.name == "bad key" {
				key = "../escape"
			}
			if err := store.WriteSection(key, tc.heading, tc.text, false); err == nil {
				t.Errorf("WriteSection accepted %s", tc.name)
			}
		})
	}
}

func TestWriteSectionCapsTheFileWithoutPartialWrites(t *testing.T) {
	store := testStore(t)
	key := "proj-abc123"
	path := store.Path(key)
	if err := store.WriteSection(key, "First", strings.Repeat("a", 100), false); err != nil {
		t.Fatalf("WriteSection: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	big := strings.Repeat("b", MaxFileBytes)
	if err := store.WriteSection(key, "Second", big, false); err == nil {
		t.Fatal("WriteSection accepted a note past the file cap")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(after) != string(before) {
		t.Errorf("the file changed although the write was refused")
	}

	entries, err := os.ReadDir(store.Dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".memory-") {
			t.Errorf("a temporary file was left behind: %s", entry.Name())
		}
	}
}

func TestWriteAgentSectionUsesItsOwnFile(t *testing.T) {
	store := testStore(t)
	if err := store.WriteSection("proj-abc123", "Main", "main note", false); err != nil {
		t.Fatalf("WriteSection: %v", err)
	}
	if err := store.WriteAgentSection("proj-abc123", "researcher", "Lessons", "the API paginates", false); err != nil {
		t.Fatalf("WriteAgentSection: %v", err)
	}

	main, _, _ := store.Read("proj-abc123")
	if strings.Contains(main, "pagination") || strings.Contains(main, "Lessons") {
		t.Errorf("the agent note reached the main file: %q", main)
	}
	agent, ok, err := store.ReadAgent("proj-abc123", "researcher")
	if err != nil || !ok {
		t.Fatalf("ReadAgent = ok %v, err %v", ok, err)
	}
	if !strings.Contains(agent, "## Lessons") || !strings.Contains(agent, "the API paginates") {
		t.Errorf("agent file = %q", agent)
	}
	if err := store.WriteAgentSection("proj-abc123", "", "x", "y", false); err == nil {
		t.Error("WriteAgentSection accepted an empty agent name")
	}
}

func TestProjectFileText(t *testing.T) {
	work := t.TempDir()
	if _, ok, err := ProjectFileText(work); err != nil || ok {
		t.Fatalf("ProjectFileText on a bare project = ok %v, err %v; want false, nil", ok, err)
	}
	dir := filepath.Join(work, ".benett")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.md"), []byte("## Project\n\nuse tabs"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	text, ok, err := ProjectFileText(work)
	if err != nil || !ok {
		t.Fatalf("ProjectFileText = ok %v, err %v", ok, err)
	}
	if !strings.Contains(text, "use tabs") {
		t.Errorf("project layer = %q", text)
	}
}

func TestProjectFileTextIsBounded(t *testing.T) {
	work := t.TempDir()
	dir := filepath.Join(work, ".benett")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	big := strings.Repeat("a", MaxFileBytes+100)
	if err := os.WriteFile(filepath.Join(dir, "memory.md"), []byte(big), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	text, ok, err := ProjectFileText(work)
	if err != nil || !ok {
		t.Fatalf("ProjectFileText = ok %v, err %v; want true, nil", ok, err)
	}
	if len(text) > MaxFileBytes {
		t.Errorf("ProjectFileText returned %d bytes, want at most %d", len(text), MaxFileBytes)
	}
	if len(text) == 0 {
		t.Error("ProjectFileText returned nothing for a non-empty file")
	}
}

func TestWriteSectionConcurrentWritersKeepEveryNote(t *testing.T) {
	store := testStore(t)
	headings := []string{"Alpha", "Beta", "Gamma", "Delta"}
	var wg sync.WaitGroup
	for _, heading := range headings {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				if err := store.WriteSection("proj-abc123", heading, "note of "+heading, false); err != nil {
					t.Errorf("WriteSection(%s): %v", heading, err)
					return
				}
			}
		}()
	}
	wg.Wait()

	text, ok, err := store.Read("proj-abc123")
	if err != nil || !ok {
		t.Fatalf("Read = ok %v, err %v; want true, nil", ok, err)
	}
	for _, heading := range headings {
		if !strings.Contains(text, "## "+heading) {
			t.Errorf("the memory file lost the section %q:\n%s", heading, text)
		}
		if !strings.Contains(text, "note of "+heading) {
			t.Errorf("the memory file lost the note of %q:\n%s", heading, text)
		}
	}
}

func TestIndexBounds(t *testing.T) {
	short := "## Preferences\n\nNo emojis.\n"
	if got := Index(short); got != short {
		t.Errorf("short text was changed: %q", got)
	}
	if got := Index("  \n "); got != "" {
		t.Errorf("blank text indexed to %q, want empty", got)
	}

	lines200 := make([]string, 200)
	for i := range lines200 {
		lines200[i] = "line"
	}
	exact := strings.Join(lines200, "\n") + "\n"
	if got := Index(exact); got != exact {
		t.Errorf("200 lines were cut: %d bytes", len(got))
	}

	lines201 := append(append([]string(nil), lines200...), "THE LAST LINE")
	cut := Index(strings.Join(lines201, "\n"))
	if !strings.HasSuffix(cut, TruncatedMarker) {
		t.Errorf("a 201-line text was not marked as cut: %q", cut)
	}
	if strings.Contains(cut, "THE LAST LINE") {
		t.Errorf("the 201st line reached the index")
	}
	if strings.Count(cut, "line") != 200 {
		t.Errorf("the index holds %d lines, want 200", strings.Count(cut, "line"))
	}

	// The byte cap hits first on long lines.
	long := strings.Repeat("x", MaxIndexBytes) + "\nsecond"
	cut = Index(long)
	if !strings.HasSuffix(cut, TruncatedMarker) {
		t.Errorf("an oversized text was not marked as cut")
	}
	body := strings.TrimSuffix(cut, TruncatedMarker)
	if len(body) > MaxIndexBytes {
		t.Errorf("the index holds %d bytes, want at most %d", len(body), MaxIndexBytes)
	}
	if strings.Contains(cut, "second") {
		t.Errorf("the text past the byte cap reached the index")
	}

	// A multi-byte character on the boundary is not split.
	multi := strings.Repeat("é", MaxIndexBytes)
	cut = Index(multi)
	body = strings.TrimSuffix(cut, TruncatedMarker)
	if !utf8.ValidString(body) {
		t.Errorf("the byte cut broke a UTF-8 sequence")
	}
	if len(body) > MaxIndexBytes {
		t.Errorf("the index holds %d bytes, want at most %d", len(body), MaxIndexBytes)
	}
}

func TestSectionLookup(t *testing.T) {
	doc := "## Preferences\n\nNo emojis.\n\nparagraph two\n\n## Tests\n\nRun go test.\n"
	if got, ok := Section(doc, "Preferences"); !ok || got != "No emojis.\n\nparagraph two" {
		t.Errorf("Section = %q, ok %v", got, ok)
	}
	if got, ok := Section(doc, "## Tests"); !ok || got != "Run go test." {
		t.Errorf("Section with hashes = %q, ok %v", got, ok)
	}
	if _, ok := Section(doc, "Missing"); ok {
		t.Error("a missing section was found")
	}
}

func TestPreview(t *testing.T) {
	secret := "sk-ant-api03-" + strings.Repeat("z", 24)
	out, err := Preview("Preferences", "No emojis. "+secret, false)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	for _, want := range []string{"Preferences", "No emojis.", "[REDACTED]", "append"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, secret) {
		t.Errorf("preview leaked the secret: %q", out)
	}
	if out, err := Preview("Preferences", "new body", true); err != nil || !strings.Contains(out, "replace") {
		t.Errorf("replace preview = %q, err %v", out, err)
	}
	if _, err := Preview("", "body", false); err == nil {
		t.Error("Preview accepted an empty heading")
	}
	if _, err := Preview("H", "", false); err == nil {
		t.Error("Preview accepted an empty text")
	}
}

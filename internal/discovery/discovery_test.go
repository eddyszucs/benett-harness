package discovery

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestScanTreatsAMissingRootAsEmpty(t *testing.T) {
	visited := 0
	err := Scan(Options{Root: filepath.Join(t.TempDir(), "missing"), Kind: "skills"}, func(Entry) error {
		visited++
		return nil
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if visited != 0 {
		t.Errorf("visited %d entries, want none", visited)
	}
}

func TestScanFiltersEntriesAndReadsTheNamedFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "beta", "SKILL.md"), "beta")
	writeFile(t, filepath.Join(root, "alpha", "SKILL.md"), "alpha")
	writeFile(t, filepath.Join(root, "notes.txt"), "not a candidate")
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	var got []Entry
	err := Scan(Options{
		Root: root,
		Kind: "skills",
		Dirs: true,
		File: "SKILL.md",
	}, func(entry Entry) error {
		got = append(got, entry)
		return nil
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(got), got)
	}
	if got[0].Name != "alpha" || got[1].Name != "beta" {
		t.Errorf("entries = %q, %q, want them sorted by name", got[0].Name, got[1].Name)
	}
	if got[0].ID != "alpha" || !got[0].Directory {
		t.Errorf("entry = %+v, want the directory candidate", got[0])
	}
	if got[0].Path != filepath.Join(root, "alpha", "SKILL.md") {
		t.Errorf("path = %q", got[0].Path)
	}
	if got[0].Dir != filepath.Join(root, "alpha") {
		t.Errorf("dir = %q", got[0].Dir)
	}
	if string(got[0].Data) != "alpha" {
		t.Errorf("data = %q, want alpha", got[0].Data)
	}
	if got[0].Root == "" {
		t.Error("root is empty")
	}
}

func TestScanMatchesExtensionsAndFoldsOnlyOnRequest(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "one.md"), "one")
	writeFile(t, filepath.Join(root, "two.MD"), "two")
	writeFile(t, filepath.Join(root, "three.txt"), "three")

	scan := func(fold bool) []string {
		var ids []string
		err := Scan(Options{
			Root:           root,
			Kind:           "agents",
			Extensions:     []string{".md"},
			FoldExtensions: fold,
		}, func(entry Entry) error {
			ids = append(ids, entry.ID)
			return nil
		})
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		return ids
	}

	if got := scan(false); strings.Join(got, ",") != "one" {
		t.Errorf("exact extensions = %v, want [one]", got)
	}
	if got := scan(true); strings.Join(got, ",") != "one,two" {
		t.Errorf("folded extensions = %v, want [one two]", got)
	}
}

func TestScanAppliesTheWarnOrFailPolicy(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "good.md"), "ok")
	writeFile(t, filepath.Join(root, "huge.md"), strings.Repeat("x", 65))

	var warnings []error
	var visited []string
	err := Scan(Options{
		Root:         root,
		Kind:         "commands",
		Item:         "command",
		Extensions:   []string{".md"},
		MaxFileBytes: 64,
		Policy:       PolicyWarn,
		Warn:         func(err error) { warnings = append(warnings, err) },
	}, func(entry Entry) error {
		visited = append(visited, entry.ID)
		return nil
	})
	if err != nil {
		t.Fatalf("Scan(PolicyWarn): %v", err)
	}
	if len(visited) != 1 || visited[0] != "good" {
		t.Errorf("visited = %v, want [good]", visited)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one", warnings)
	}
	if !strings.Contains(warnings[0].Error(), "larger than 64 bytes") {
		t.Errorf("warning = %q, want the size cap named", warnings[0])
	}
	if !strings.Contains(warnings[0].Error(), "read the command") {
		t.Errorf("warning = %q, want the entry named", warnings[0])
	}

	err = Scan(Options{
		Root:         root,
		Kind:         "commands",
		Item:         "command",
		Extensions:   []string{".md"},
		MaxFileBytes: 64,
		Policy:       PolicyFail,
	}, func(Entry) error { return nil })
	if err == nil {
		t.Fatal("Scan(PolicyFail) returned no error")
	}
	if !strings.Contains(err.Error(), "larger than 64 bytes") {
		t.Errorf("error = %q, want the size cap named", err)
	}
}

func TestScanAppliesThePolicyToAVisitError(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "one.md"), "one")
	writeFile(t, filepath.Join(root, "two.md"), "two")

	var warnings []error
	err := Scan(Options{
		Root:       root,
		Kind:       "agents",
		Extensions: []string{".md"},
		Policy:     PolicyWarn,
		Warn:       func(err error) { warnings = append(warnings, err) },
	}, func(entry Entry) error {
		if entry.ID == "one" {
			return errors.New("parse one")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Scan(PolicyWarn): %v", err)
	}
	if len(warnings) != 1 || warnings[0].Error() != "parse one" {
		t.Errorf("warnings = %v, want the parse error", warnings)
	}

	err = Scan(Options{
		Root:       root,
		Kind:       "agents",
		Extensions: []string{".md"},
		Policy:     PolicyFail,
	}, func(entry Entry) error {
		return errors.New("parse " + entry.ID)
	})
	if err == nil || err.Error() != "parse one" {
		t.Errorf("Scan(PolicyFail) error = %v, want the parse error", err)
	}
}

// TestScanConfineToRefusesARootThatResolvesOutsideIt checks the nested
// root rule: a scan whose root is a link out of the confining parent is
// refused as a whole, while a root genuinely inside the parent scans
// normally.
func TestScanConfineToRefusesARootThatResolvesOutsideIt(t *testing.T) {
	parent := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "escaped", "SKILL.md"), "escaped")
	writeFile(t, filepath.Join(parent, "skills", "kept", "SKILL.md"), "kept")
	link := filepath.Join(parent, "skills-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	var visited []string
	err := Scan(Options{
		Root:      link,
		Kind:      "skills",
		Dirs:      true,
		File:      "SKILL.md",
		ConfineTo: parent,
	}, func(entry Entry) error {
		visited = append(visited, entry.ID)
		return nil
	})
	if err == nil {
		t.Fatal("Scan of a root resolving outside ConfineTo returned no error")
	}
	if !strings.Contains(err.Error(), "resolves outside") {
		t.Errorf("error = %q, want the confinement refusal named", err)
	}
	if len(visited) != 0 {
		t.Errorf("visited = %v, want nothing from outside the parent", visited)
	}

	visited = nil
	err = Scan(Options{
		Root:      filepath.Join(parent, "skills"),
		Kind:      "skills",
		Dirs:      true,
		File:      "SKILL.md",
		ConfineTo: parent,
	}, func(entry Entry) error {
		visited = append(visited, entry.ID)
		return nil
	})
	if err != nil {
		t.Fatalf("Scan inside ConfineTo: %v", err)
	}
	if len(visited) != 1 || visited[0] != "kept" {
		t.Errorf("visited = %v, want [kept]", visited)
	}
}

func TestSafeFileRefusesAnEmptyRoot(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "file.md")
	writeFile(t, path, "content")

	if err := SafeFile("", path); err == nil {
		t.Fatal("SafeFile with an empty root accepted the file")
	}
	if err := SafeFile(root, path); err != nil {
		t.Errorf("SafeFile inside its root: %v", err)
	}
}

func TestScanRefusesALinkOutsideTheRoot(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeFile(t, outside, "outside")
	writeFile(t, filepath.Join(root, "ok.md"), "inside")
	if err := os.Symlink(outside, filepath.Join(root, "escape.md")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	var warnings []error
	var visited []string
	err := Scan(Options{
		Root:       root,
		Kind:       "agents",
		Item:       "agent",
		Extensions: []string{".md"},
		Policy:     PolicyWarn,
		Warn:       func(err error) { warnings = append(warnings, err) },
	}, func(entry Entry) error {
		visited = append(visited, entry.ID)
		return nil
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(visited) != 1 || visited[0] != "ok" {
		t.Errorf("visited = %v, want only the file inside the root", visited)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one", warnings)
	}
	if !strings.Contains(warnings[0].Error(), "escape.md") {
		t.Errorf("warning = %q, want it to name the refused link", warnings[0])
	}

	// AllowLinks is the explicit deviation: it follows the link.
	visited = nil
	err = Scan(Options{
		Root:       root,
		Kind:       "agents",
		Extensions: []string{".md"},
		AllowLinks: true,
	}, func(entry Entry) error {
		visited = append(visited, entry.ID)
		return nil
	})
	if err != nil {
		t.Fatalf("Scan(AllowLinks): %v", err)
	}
	if len(visited) != 2 {
		t.Errorf("visited = %v, want both files with AllowLinks", visited)
	}
}

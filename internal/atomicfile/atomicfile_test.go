package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteJSONWritesIndentedJSONWithNewlineAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")

	if err := WriteJSON(path, map[string]string{"key": "value"}, 0o600); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	want := "{\n  \"key\": \"value\"\n}\n"
	if string(data) != want {
		t.Errorf("content = %q, want %q", data, want)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", info.Mode().Perm())
		}
	}
	assertNoDebris(t, filepath.Dir(path))
}

func TestWriteFileReplacesAndKeepsNoDebris(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := WriteFile(path, []byte("new content"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new content" {
		t.Errorf("content = %q, err = %v, want the new content", data, err)
	}
	assertNoDebris(t, filepath.Dir(path))
}

func TestWriteJSONRefusesAnUnencodableValueWithoutCreatingTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")

	if err := WriteJSON(path, make(chan int), 0o600); err == nil {
		t.Fatal("an unencodable value was written")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the file exists after a refused encode: %v", err)
	}
	assertNoDebris(t, filepath.Dir(path))
}

func TestWriteFileFailsCleanlyInAMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "file.json")

	if err := WriteJSON(path, map[string]int{"a": 1}, 0o600); err == nil {
		t.Fatal("a write into a missing directory succeeded")
	}
	assertNoDebris(t, filepath.Dir(path))
}

// assertNoDebris checks that no temporary file of a write is left behind.
func assertNoDebris(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			t.Errorf("temporary file left behind: %s", entry.Name())
		}
	}
}

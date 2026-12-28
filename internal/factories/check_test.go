package factories

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckLibraryLintsAndReplays(t *testing.T) {
	root := t.TempDir()
	writeFactoryFile(t, root, "coding", factoryWith(t, "coding", nil))

	// A fixture that the factory's trigger fires on and its closing step
	// can prove.
	tests := filepath.Join(root, "coding", "tests")
	if err := os.MkdirAll(tests, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tests, "parser-fix.jsonl"), []byte(TraceToJSONL(traceFixture())), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	result := CheckLibrary(root, LayerProject, t.TempDir(), nil)
	if !result.OK {
		t.Fatalf("the check failed: %+v", result.Findings)
	}
	if result.Factories != 1 || result.Fixtures != 1 {
		t.Errorf("factories = %d, fixtures = %d", result.Factories, result.Fixtures)
	}
	if report := RenderCheckResult(result); !strings.Contains(report, "OK") {
		t.Errorf("report = %q", report)
	}
}

func TestCheckLibraryFailsOnABrokenFixture(t *testing.T) {
	root := t.TempDir()
	writeFactoryFile(t, root, "coding", factoryWith(t, "coding", nil))
	tests := filepath.Join(root, "coding", "tests")
	if err := os.MkdirAll(tests, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tests, "broken.jsonl"), []byte("{not json}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	result := CheckLibrary(root, LayerProject, t.TempDir(), nil)
	if result.OK {
		t.Fatal("a broken fixture passed the check")
	}
	if !strings.Contains(RenderCheckResult(result), "fixture-jsonl") {
		t.Errorf("report = %q", RenderCheckResult(result))
	}
}

func TestCheckLibraryReportsALibraryThatIsNotThere(t *testing.T) {
	result := CheckLibrary(filepath.Join(t.TempDir(), "missing"), LayerProject, t.TempDir(), nil)
	if result.OK || len(result.Findings) == 0 {
		t.Fatalf("a missing library passed: %+v", result)
	}
	if result.Findings[0].Rule != "library" {
		t.Errorf("finding = %+v", result.Findings[0])
	}
}

func TestCheckLibraryRefusesAFactoryWithLintErrors(t *testing.T) {
	root := t.TempDir()
	writeFactoryFile(t, root, "broken", "not a factory\n")

	result := CheckLibrary(root, LayerProject, t.TempDir(), nil)
	if result.OK {
		t.Fatal("an invalid factory passed the check")
	}
	if result.Factories != 1 {
		t.Errorf("factories = %d", result.Factories)
	}
}

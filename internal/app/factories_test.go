package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/factories"
)

// factoryLibrary writes one valid factory under the project library of a
// temporary project and returns the project.
func factoryLibrary(t *testing.T) string {
	t.Helper()

	project := t.TempDir()
	dir := filepath.Join(project, ".benett", "factories", "coding")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	text := `---
name: Coding
description: How to change code here.
metadata:
  openfactories/scope: code-style
  openfactories/triggers:
    intent:
      - phrases: ["fix the bug"]
  openfactories/closing:
    - step: 2
      id: tested
      attest: true
---

## Steps
1. Make the change.

## Closing steps
2. Run the tests.
`
	if err := os.WriteFile(filepath.Join(dir, factories.FileName), []byte(text), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return project
}

func TestCheckFactoriesLintsTheProjectLibrary(t *testing.T) {
	project := factoryLibrary(t)
	var out bytes.Buffer

	if err := CheckFactories(&out, "", project, false); err != nil {
		t.Fatalf("CheckFactories: %v", err)
	}
	if !strings.Contains(out.String(), "1 factory(ies)") {
		t.Errorf("output = %q", out.String())
	}
	if !strings.Contains(out.String(), "OK") {
		t.Errorf("output = %q", out.String())
	}
}

func TestCheckFactoriesFailsOnALibraryWithErrors(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, ".benett", "factories", "broken")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, factories.FileName), []byte("no frontmatter"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	var out bytes.Buffer
	if err := CheckFactories(&out, "", project, false); err == nil {
		t.Fatal("a library with errors passed the check")
	}
	if !strings.Contains(out.String(), "frontmatter") {
		t.Errorf("output = %q", out.String())
	}
}

func TestCheckFactoriesPrintsJSONOnRequest(t *testing.T) {
	project := factoryLibrary(t)
	var out bytes.Buffer

	if err := CheckFactories(&out, "", project, true); err != nil {
		t.Fatalf("CheckFactories: %v", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(out.String()), "{") {
		t.Errorf("output = %q", out.String())
	}
}

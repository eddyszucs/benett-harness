package mcp

import (
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestProviderToolNameIsValidAndDeterministic(t *testing.T) {
	first := providerToolName("filesystem", "read_text_file")
	second := providerToolName("filesystem", "read_text_file")
	if first != second {
		t.Fatalf("the alias is not deterministic: %q and %q", first, second)
	}
	if !provider.ValidateToolName(first) {
		t.Fatalf("the alias %q is not accepted by the providers", first)
	}
	if strings.Contains(first, "/") {
		t.Fatalf("the alias %q still contains a slash", first)
	}
}

func TestProviderToolNameAvoidsCollisions(t *testing.T) {
	a := providerToolName("server", "read/file")
	b := providerToolName("server", "read-file")
	if a == b {
		t.Fatalf("two different tools have the same alias: %q", a)
	}
	if !provider.ValidateToolName(a) || !provider.ValidateToolName(b) {
		t.Fatalf("an alias is invalid: %q / %q", a, b)
	}
}

func TestProviderToolNameFitsTheLimit(t *testing.T) {
	name := providerToolName(strings.Repeat("server", 20), strings.Repeat("tool", 20))
	if len(name) > 64 {
		t.Fatalf("the alias is %d bytes, want at most 64", len(name))
	}
	if !provider.ValidateToolName(name) {
		t.Fatalf("the truncated alias is invalid: %q", name)
	}
}

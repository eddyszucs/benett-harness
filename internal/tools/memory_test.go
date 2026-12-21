package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/memory"
)

func TestTheMemoryToolsDeclareTheirContract(t *testing.T) {
	store := memory.NewStore(t.TempDir())
	write := NewMemoryWrite(WithMemory(store, "proj-abc123", nil))
	read := NewMemoryRead(WithMemory(store, "proj-abc123", nil))

	if got := write.Name(); got != "memory_write" {
		t.Errorf("name = %q, want memory_write", got)
	}
	if got := read.Name(); got != "memory_read" {
		t.Errorf("name = %q, want memory_read", got)
	}
	for _, tool := range []Tool{write, read} {
		if tool.Description() == "" {
			t.Errorf("%s has no description", tool.Name())
		}
		schema := tool.Schema()
		if kind, _ := schema["type"].(string); kind != "object" {
			t.Errorf("%s schema type = %q, want object", tool.Name(), kind)
		}
		props, _ := schema["properties"].(map[string]any)
		for _, req := range requiredOf(schema) {
			if _, ok := props[req]; !ok {
				t.Errorf("%s requires %q but does not declare it", tool.Name(), req)
			}
		}
	}

	if _, ok := any(write).(Previewer); !ok {
		t.Error("memory_write has no preview: the approval modal cannot show the note")
	}
}

func requiredOf(schema map[string]any) []string {
	if names, ok := schema["required"].([]string); ok {
		return names
	}
	return nil
}

func TestMemoryWriteAndRead(t *testing.T) {
	store := memory.NewStore(t.TempDir())
	enabled := true
	write := NewMemoryWrite(WithMemory(store, "proj-abc123", func() bool { return enabled }))
	read := NewMemoryRead(WithMemory(store, "proj-abc123", func() bool { return enabled }))

	out, err := write.Run(context.Background(), map[string]any{
		"heading": "Preferences",
		"text":    "No emojis in commit messages.",
	})
	if err != nil {
		t.Fatalf("memory_write: %v", err)
	}
	for _, want := range []string{"Preferences", "bytes"} {
		if !strings.Contains(out, want) {
			t.Errorf("confirmation %q does not contain %q", out, want)
		}
	}

	got, err := read.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("memory_read: %v", err)
	}
	if !strings.Contains(got, "## Preferences") || !strings.Contains(got, "No emojis") {
		t.Errorf("memory_read = %q", got)
	}

	// Append by default, replace when asked.
	if _, err := write.Run(context.Background(), map[string]any{
		"heading": "Preferences",
		"text":    "English only.",
	}); err != nil {
		t.Fatalf("second memory_write: %v", err)
	}
	got, err = read.Run(context.Background(), map[string]any{"heading": "Preferences"})
	if err != nil {
		t.Fatalf("memory_read heading: %v", err)
	}
	if !strings.Contains(got, "No emojis") || !strings.Contains(got, "English only.") {
		t.Errorf("append lost a paragraph: %q", got)
	}
	if _, err := write.Run(context.Background(), map[string]any{
		"heading": "Preferences",
		"text":    "Tabs for indentation.",
		"replace": true,
	}); err != nil {
		t.Fatalf("replace memory_write: %v", err)
	}
	got, err = read.Run(context.Background(), map[string]any{"heading": "Preferences"})
	if err != nil {
		t.Fatalf("memory_read heading: %v", err)
	}
	if got != "Tabs for indentation." {
		t.Errorf("replace read = %q, want only the new body", got)
	}

	if _, err := read.Run(context.Background(), map[string]any{"heading": "Missing"}); err == nil {
		t.Error("memory_read found a missing section")
	}

	// The switch is read at run time.
	enabled = false
	if _, err := write.Run(context.Background(), map[string]any{"heading": "X", "text": "y"}); err == nil ||
		!strings.Contains(err.Error(), "memory is off for this session") {
		t.Errorf("memory_write while off = %v", err)
	}
	if _, err := read.Run(context.Background(), map[string]any{}); err == nil ||
		!strings.Contains(err.Error(), "memory is off for this session") {
		t.Errorf("memory_read while off = %v", err)
	}
}

func TestMemoryReadMissingFileAndCap(t *testing.T) {
	store := memory.NewStore(t.TempDir())
	read := NewMemoryRead(WithMemory(store, "proj-abc123", nil))

	out, err := read.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("memory_read on empty store: %v", err)
	}
	if !strings.Contains(out, "No memory") {
		t.Errorf("memory_read on empty store = %q", out)
	}

	big := strings.Repeat("a", memory.MaxReadBytes+100)
	if err := store.WriteSection("proj-abc123", "Big", big, false); err != nil {
		t.Fatalf("seed: %v", err)
	}
	out, err = read.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("memory_read: %v", err)
	}
	if !strings.Contains(out, "memory truncated") {
		t.Errorf("a capped read is not marked: %q", out[len(out)-80:])
	}
	if len(out) > memory.MaxReadBytes+200 {
		t.Errorf("the capped read is %d bytes, want about %d", len(out), memory.MaxReadBytes)
	}
}

func TestMemoryWritePreview(t *testing.T) {
	store := memory.NewStore(t.TempDir())
	write := NewMemoryWrite(WithMemory(store, "proj-abc123", nil))
	secret := "sk-ant-api03-" + strings.Repeat("q", 24)

	out, err := write.Preview(map[string]any{
		"heading": "Preferences",
		"text":    "Remember: " + secret,
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	for _, want := range []string{"Preferences", "Remember:", "[REDACTED]"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, secret) {
		t.Errorf("preview shows the secret: %q", out)
	}
	if _, err := write.Preview(map[string]any{"heading": "H"}); err == nil {
		t.Error("Preview accepted a call without text")
	}
}

func TestMemoryToolsBoundToAnAgent(t *testing.T) {
	store := memory.NewStore(t.TempDir())
	agentWrite := NewMemoryWrite(
		WithMemory(store, "proj-abc123", nil),
		WithMemoryAgent("researcher"),
	)
	agentRead := NewMemoryRead(
		WithMemory(store, "proj-abc123", nil),
		WithMemoryAgent("researcher"),
	)
	if _, err := agentWrite.Run(context.Background(), map[string]any{
		"heading": "Lessons",
		"text":    "the API paginates",
	}); err != nil {
		t.Fatalf("agent memory_write: %v", err)
	}

	if _, ok, _ := store.Read("proj-abc123"); ok {
		t.Error("the agent write created the main memory file")
	}
	out, err := agentRead.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("agent memory_read: %v", err)
	}
	if !strings.Contains(out, "the API paginates") {
		t.Errorf("agent memory_read = %q", out)
	}
}

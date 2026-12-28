package agent

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// pruneItem is one tool result of a pruning test conversation.
type pruneItem struct {
	id    string
	name  string // empty means no tool_use block names this id
	input map[string]any
	text  string
}

// buildPruneTurn builds an assistant message of the tool_use blocks with a
// name, followed by one tool message per result. A result is its own message
// so its position is easy to reason about.
func buildPruneTurn(items []pruneItem) []provider.Message {
	var uses []provider.Content
	for _, item := range items {
		if item.name == "" {
			continue
		}
		input := item.input
		if input == nil {
			input = map[string]any{}
		}
		uses = append(uses, provider.Content{
			Type:  provider.BlockToolUse,
			ID:    item.id,
			Name:  item.name,
			Input: input,
		})
	}

	var messages []provider.Message
	if len(uses) > 0 {
		messages = append(messages, provider.Message{Role: provider.RoleAssistant, Content: uses})
	}
	for _, item := range items {
		messages = append(messages, provider.Message{
			Role: provider.RoleTool,
			Content: []provider.Content{{
				Type:      provider.BlockToolResult,
				ToolUseID: item.id,
				Text:      item.text,
			}},
		})
	}
	return messages
}

// buildPruneTurns builds a conversation of turns in order.
func buildPruneTurns(turns ...[]pruneItem) []provider.Message {
	var messages []provider.Message
	for _, turn := range turns {
		messages = append(messages, buildPruneTurn(turn)...)
	}
	return messages
}

// pruneResultBlocks collects the tool result blocks of messages in order.
func pruneResultBlocks(messages []provider.Message) []provider.Content {
	var blocks []provider.Content
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == provider.BlockToolResult {
				blocks = append(blocks, block)
			}
		}
	}
	return blocks
}

// pruneMarker is the prefix that marks a pruned result and names the tool
// and the size of the omitted result.
func pruneMarker(name string, size int) string {
	if name == "" {
		name = "a tool"
	}
	return fmt.Sprintf("[tool result from %s pruned (%d bytes", name, size)
}

func TestPruneToolResults(t *testing.T) {
	large := strings.Repeat("x", 5000)
	old := pruneMinBytes + 1
	small := strings.Repeat("s", 100)

	items := func(count int, text string) []pruneItem {
		out := make([]pruneItem, count)
		for i := range out {
			out[i] = pruneItem{
				id:   fmt.Sprintf("use-%d", i+1),
				name: fmt.Sprintf("tool_%d", i+1),
				text: text,
			}
		}
		return out
	}

	cases := []struct {
		name       string
		turns      [][]pruneItem
		wantPruned []int
	}{
		{
			name: "prunes old large results beyond the last five across turns",
			turns: [][]pruneItem{
				{
					{id: "use-1", name: "read_file", text: large},
					{id: "use-2", name: "shell", text: large},
					{id: "use-3", name: "grep", text: large},
					{id: "use-4", name: "glob", text: large},
					{id: "use-5", name: "ls", text: large},
					{id: "use-6", name: "edit_file", text: large},
					{id: "use-7", name: "write_file", text: large},
				},
				{
					{id: "use-8", name: "read_file", text: large},
				},
			},
			wantPruned: []int{0, 1},
		},
		{
			name: "keeps the most recent five old results verbatim",
			turns: [][]pruneItem{
				items(5, large),
				{
					{id: "use-6", name: "read_file", text: large},
				},
			},
		},
		{
			name: "keeps every result of the latest turn whole",
			turns: [][]pruneItem{
				items(6, large),
			},
		},
		{
			name: "old results prune while the latest turn keeps all six whole",
			turns: [][]pruneItem{
				{
					{id: "use-1", name: "read_file", text: large},
					{id: "use-2", name: "shell", text: large},
					{id: "use-3", name: "grep", text: large},
					{id: "use-4", name: "glob", text: large},
					{id: "use-5", name: "ls", text: large},
					{id: "use-6", name: "edit_file", text: large},
					{id: "use-7", name: "write_file", text: large},
				},
				{
					{id: "use-8", name: "tool_8", text: large},
					{id: "use-9", name: "tool_9", text: large},
					{id: "use-10", name: "tool_10", text: large},
					{id: "use-11", name: "tool_11", text: large},
					{id: "use-12", name: "tool_12", text: large},
					{id: "use-13", name: "tool_13", text: large},
				},
			},
			wantPruned: []int{0, 1},
		},
		{
			name: "never prunes small results even when old",
			turns: [][]pruneItem{
				{
					{id: "use-1", name: "read_file", text: strings.Repeat("a", pruneMinBytes)},
					{id: "use-2", name: "read_files", text: small},
					{id: "use-3", name: "grep", text: strings.Repeat("b", old)},
					{id: "use-4", name: "tool_4", text: large},
					{id: "use-5", name: "tool_5", text: large},
					{id: "use-6", name: "tool_6", text: large},
					{id: "use-7", name: "tool_7", text: large},
					{id: "use-8", name: "tool_8", text: large},
				},
				{
					{id: "use-9", name: "read_file", text: large},
				},
			},
			wantPruned: []int{2},
		},
		{
			name: "missing tool use falls back to a tool",
			turns: [][]pruneItem{
				{
					{id: "use-1", text: large},
					{id: "use-2", text: large},
					{id: "use-3", text: large},
					{id: "use-4", text: large},
					{id: "use-5", text: large},
					{id: "use-6", text: large},
				},
				{
					{id: "use-7", name: "read_file", text: large},
				},
			},
			wantPruned: []int{0},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var flat []pruneItem
			for _, turn := range tc.turns {
				flat = append(flat, turn...)
			}

			before := buildPruneTurns(tc.turns...)
			origTexts := make([]string, len(flat))
			for i, item := range flat {
				origTexts[i] = item.text
			}
			origMessages := len(before)
			origContent := make([]int, len(before))
			for i, message := range before {
				origContent[i] = len(message.Content)
			}

			after := pruneToolResults(before, nil, "")

			if len(after) != origMessages {
				t.Fatalf("message count = %d, want %d", len(after), origMessages)
			}
			for i, message := range after {
				if len(message.Content) != origContent[i] {
					t.Errorf("message %d has %d blocks, want %d", i, len(message.Content), origContent[i])
				}
				if message.Role != before[i].Role {
					t.Errorf("message %d role = %q, want %q", i, message.Role, before[i].Role)
				}
			}

			blocks := pruneResultBlocks(after)
			if len(blocks) != len(flat) {
				t.Fatalf("result count = %d, want %d", len(blocks), len(flat))
			}
			pruned := make(map[int]bool, len(tc.wantPruned))
			for _, idx := range tc.wantPruned {
				pruned[idx] = true
			}
			for i, item := range flat {
				got := blocks[i].Text
				if pruned[i] {
					wantPrefix := pruneMarker(item.name, len(item.text))
					if !strings.HasPrefix(got, wantPrefix) {
						t.Errorf("result %d = %q, want it to start with %q", i, got, wantPrefix)
					}
					if !strings.Contains(got, "call it again if needed") {
						t.Errorf("result %d does not say the tool may be called again: %q", i, got)
					}
					if !strings.Contains(got, "first line: ") {
						t.Errorf("result %d does not carry the first line: %q", i, got)
					}
					if strings.Contains(item.text, "\n") && !strings.Contains(got, "last line: ") {
						t.Errorf("result %d does not carry the last line: %q", i, got)
					}
					if !strings.Contains(item.text, "\n") && strings.Contains(got, "last line: ") {
						t.Errorf("single-line result %d duplicates the first line as the last: %q", i, got)
					}
					if len(got) >= len(item.text) {
						t.Errorf("result %d was not shortened: %d bytes, was %d", i, len(got), len(item.text))
					}
				} else if got != item.text {
					t.Errorf("result %d was changed: %q", i, got)
				}
			}

			// The input must not be mutated: the old texts are still there.
			inputBlocks := pruneResultBlocks(before)
			for i := range flat {
				if inputBlocks[i].Text != origTexts[i] {
					t.Fatalf("input result %d was mutated: %q", i, inputBlocks[i].Text)
				}
			}
		})
	}
}

func TestPruneToolResultsPreservesSharedMessageContent(t *testing.T) {
	const count = 6
	big := strings.Repeat("z", pruneMinBytes+1)
	others := func() []provider.Message {
		var messages []provider.Message
		for i := 3; i <= count; i++ {
			messages = append(messages, provider.Message{
				Role: provider.RoleTool,
				Content: []provider.Content{{
					Type:      provider.BlockToolResult,
					ToolUseID: fmt.Sprintf("use-%d", i),
					Text:      big,
				}},
			})
		}
		return messages
	}()

	before := []provider.Message{
		{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "use-1", Name: "read_file"},
			{Type: provider.BlockText, Text: "assistant note"},
			{Type: provider.BlockToolUse, ID: "use-2", Name: "shell"},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "use-1", Text: big},
			{Type: provider.BlockToolResult, ToolUseID: "use-2", Text: "short"},
		}},
	}
	before = append(before, others...)
	// A later turn makes the six results above belong to earlier turns.
	before = append(before,
		provider.Message{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "use-7", Name: "read_file"},
		}},
		provider.Message{Role: provider.RoleTool, Content: []provider.Content{{
			Type:      provider.BlockToolResult,
			ToolUseID: "use-7",
			Text:      big,
		}}},
	)

	after := pruneToolResults(before, nil, "")

	if len(after) != len(before) {
		t.Fatalf("message count = %d, want %d", len(after), len(before))
	}
	if len(after[0].Content) != len(before[0].Content) {
		t.Fatalf("assistant block count = %d, want %d", len(after[0].Content), len(before[0].Content))
	}
	if after[0].Content[1].Text != "assistant note" {
		t.Errorf("assistant text = %q, want it unchanged", after[0].Content[1].Text)
	}
	if len(after[1].Content) != 2 {
		t.Fatalf("shared tool message has %d blocks, want 2", len(after[1].Content))
	}
	if got := after[1].Content[0].Text; !strings.HasPrefix(got, pruneMarker("read_file", len(big))) {
		t.Errorf("first result = %q, want it to start with %q", got, pruneMarker("read_file", len(big)))
	}
	if after[1].Content[1].Text != "short" {
		t.Errorf("kept result = %q, want it unchanged", after[1].Content[1].Text)
	}
	if got := after[len(after)-1].Content[0].Text; got != big {
		t.Errorf("latest turn result = %q, want it unchanged", got)
	}
	if before[1].Content[0].Text != big {
		t.Fatal("the input tool message content was mutated")
	}
	if before[1].Content[1].Text != "short" {
		t.Fatal("the kept block of the input message was mutated")
	}
}

func TestPrunePlaceholderCarriesStructuredMetadata(t *testing.T) {
	long := strings.Repeat("a", 200) + "\n" + strings.Repeat("b", 200)

	cases := []struct {
		name  string
		tool  string
		input map[string]any
		text  string
		want  string
	}{
		{
			name:  "path and edges",
			tool:  "read_file",
			input: map[string]any{"path": "a.go"},
			text:  "alpha\nbeta\ngamma",
			want: "[tool result from read_file pruned (16 bytes; path: a.go); call it again if needed]\n" +
				"first line: alpha\nlast line: gamma",
		},
		{
			name:  "long lines are collapsed and capped",
			tool:  "shell",
			input: map[string]any{"command": "go test ./..."},
			text:  long,
			want: "[tool result from shell pruned (401 bytes; command: go test ./...); call it again if needed]\n" +
				"first line: " + strings.Repeat("a", pruneLineBytes-len("…")) + "…\n" +
				"last line: " + strings.Repeat("b", pruneLineBytes-len("…")) + "…",
		},
		{
			name:  "keys are sorted",
			tool:  "grep",
			input: map[string]any{"path": "b.go", "command": "go test", "content": "never shown"},
			text:  "match one\nmatch two",
			want: "[tool result from grep pruned (19 bytes; command: go test; path: b.go); call it again if needed]\n" +
				"first line: match one\nlast line: match two",
		},
		{
			name:  "read_files paths",
			tool:  "read_files",
			input: map[string]any{"paths": []any{"b.go", "a.go"}},
			text:  "one\ntwo",
			want: "[tool result from read_files pruned (7 bytes; paths: b.go, a.go); call it again if needed]\n" +
				"first line: one\nlast line: two",
		},
		{
			name:  "apply_patch names the patched files",
			tool:  "apply_patch",
			input: map[string]any{"patch": "*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** Add File: b.go\n+new\n*** End Patch"},
			text:  "M a.go\nA b.go",
			want: "[tool result from apply_patch pruned (13 bytes; paths: a.go, b.go); call it again if needed]\n" +
				"first line: M a.go\nlast line: A b.go",
		},
		{
			name:  "no args and no tool name",
			tool:  "a tool",
			input: nil,
			text:  "just one line",
			want:  "[tool result from a tool pruned (13 bytes); call it again if needed]\nfirst line: just one line",
		},
		{
			name:  "edges are single line",
			tool:  "read_file",
			input: map[string]any{"path": "c.go"},
			text:  "first\tline\r\nsecond  line\r\nlast",
			want: "[tool result from read_file pruned (30 bytes; path: c.go); call it again if needed]\n" +
				"first line: first line\nlast line: last",
		},
		{
			name:  "empty result has no edge lines",
			tool:  "read_file",
			input: map[string]any{"path": "empty.go"},
			text:  "",
			want:  "[tool result from read_file pruned (0 bytes; path: empty.go); call it again if needed]",
		},
		{
			name:  "whitespace-only result has no edge lines",
			tool:  "read_file",
			input: map[string]any{"path": "blank.go"},
			text:  "\n \t\n",
			want:  "[tool result from read_file pruned (4 bytes; path: blank.go); call it again if needed]",
		},
		{
			name:  "edges skip blank leading and trailing lines",
			tool:  "read_file",
			input: map[string]any{"path": "padded.go"},
			text:  "\n\t\nreal first\nmiddle\nreal last\n   \n",
			want: "[tool result from read_file pruned (35 bytes; path: padded.go); call it again if needed]\n" +
				"first line: real first\nlast line: real last",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := prunePlaceholderText(tc.tool, tc.input, tc.text)
			if got != tc.want {
				t.Errorf("placeholder = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrunePreservesInFlightReads(t *testing.T) {
	large := strings.Repeat("x", 5000)
	coldText := "cold-first-line\n" + strings.Repeat("c", 5000) + "\ncold-last-line"

	old := []pruneItem{
		{id: "u1", name: "write_file", input: map[string]any{"path": "hot.go"}, text: "wrote hot.go (10 bytes)"},
		{id: "u2", name: "apply_patch", input: map[string]any{"patch": "*** Begin Patch\n*** Update File: patched.go\n@@\n-a\n+b\n*** End Patch"}, text: "M patched.go"},
		{id: "u3", name: "read_file", input: map[string]any{"path": "hot.go"}, text: large},
		{id: "u4", name: "grep", input: map[string]any{"path": "patched.go"}, text: large},
		{id: "u5", name: "read_files", input: map[string]any{"paths": []any{"cold.go", "patched.go"}}, text: large},
		{id: "u6", name: "read_file", input: map[string]any{"path": "cold.go"}, text: coldText},
	}
	for i := 7; i <= 11; i++ {
		old = append(old, pruneItem{
			id:    fmt.Sprintf("u%d", i),
			name:  "read_file",
			input: map[string]any{"path": fmt.Sprintf("recent%d.go", i)},
			text:  large,
		})
	}
	latest := []pruneItem{
		{id: "u12", name: "read_file", input: map[string]any{"path": "latest.go"}, text: large},
	}

	before := buildPruneTurns(old, latest)
	keep := inFlightPaths(before, "")

	after := pruneToolResults(before, keep, "")
	blocks := pruneResultBlocks(after)
	if len(blocks) != len(old)+len(latest) {
		t.Fatalf("result count = %d, want %d", len(blocks), len(old)+len(latest))
	}

	for i := 0; i < 5; i++ {
		if blocks[i].Text != old[i].text {
			t.Errorf("result %d was changed, want it kept whole: %q", i, blocks[i].Text)
		}
	}
	got := blocks[5].Text
	if !strings.HasPrefix(got, pruneMarker("read_file", len(coldText))) {
		t.Errorf("unrelated result = %q, want it pruned with the metadata marker", got)
	}
	for _, want := range []string{"path: cold.go", "first line: cold-first-line", "last line: cold-last-line"} {
		if !strings.Contains(got, want) {
			t.Errorf("unrelated pruned result = %q, want it to carry %q", got, want)
		}
	}
	if blocks[len(blocks)-1].Text != large {
		t.Error("the latest turn result was pruned, want it whole")
	}
}

func TestPruneInFlightPathsIgnoresUnsuccessfulEdits(t *testing.T) {
	messages := []provider.Message{
		{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "w1", Name: "write_file", Input: map[string]any{"path": "a.go"}},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "w1", Text: "permission denied", IsError: true},
		}},
	}

	if keep := inFlightPaths(messages, ""); keep[normalizePrunePath("a.go")] {
		t.Errorf("a failed write kept the path in flight: %v", keep)
	}

	// The same write, now successful, keeps the path in flight.
	messages[1].Content[0].IsError = false
	if keep := inFlightPaths(messages, ""); !keep[normalizePrunePath("a.go")] {
		t.Errorf("a successful write did not keep the path in flight: %v", keep)
	}
}

func TestNormalizePrunePath(t *testing.T) {
	if got, want := normalizePrunePath("./sub/../a.go"), normalizePrunePath("a.go"); got != want {
		t.Errorf("normalizePrunePath(%q) = %q, want %q", "./sub/../a.go", got, want)
	}
	upper, lower := normalizePrunePath("Dir/A.go"), normalizePrunePath("dir/a.go")
	if runtime.GOOS == "windows" && upper != lower {
		t.Errorf("on Windows paths should compare case-insensitively: %q != %q", upper, lower)
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" && upper == lower {
		t.Errorf("outside Windows and macOS paths should compare case-sensitively: %q == %q", upper, lower)
	}
	// The declared delta: macOS folds case like Windows (the
	// workspace rule), Linux does not.
	if got := normalizePrunePathOn("Dir/A.go", "darwin"); got != normalizePrunePathOn("dir/a.go", "darwin") {
		t.Errorf("on macOS paths should compare case-insensitively: %q", got)
	}
	if got := normalizePrunePathOn("Dir/A.go", "linux"); got == normalizePrunePathOn("dir/a.go", "linux") {
		t.Errorf("on Linux paths should compare case-sensitively: %q", got)
	}
}

// fakeGHPToken is a clearly fake token shaped like the credential pattern
// the redactor knows, long enough to match it.
var fakeGHPToken = "ghp_" + strings.Repeat("1234567890", 4)

// fakeBearerToken is a clearly fake Bearer token long enough to match the
// redactor pattern.
var fakeBearerToken = "Bearer " + strings.Repeat("abcdefghij", 4)

func TestPrunePlaceholderRedactsBeforeTruncation(t *testing.T) {
	t.Run("command argument", func(t *testing.T) {
		command := "curl -H " + fakeBearerToken + " -d " + fakeGHPToken
		got := prunePlaceholderText("shell", map[string]any{"command": command}, "ok\nlast")
		if !strings.Contains(got, "[REDACTED]") {
			t.Errorf("the placeholder does not redact the command: %s", got)
		}
		for _, secret := range []string{fakeGHPToken, fakeBearerToken, "ghp_", "Bearer " + "abcdefghij"} {
			if strings.Contains(got, secret) {
				t.Errorf("the placeholder keeps a fragment of the secret %q:\n%s", secret, got)
			}
		}
	})

	t.Run("secret straddling the argument cap", func(t *testing.T) {
		// The summary is capped at pruneArgBytes with a 3-byte ellipsis, so
		// the kept body is pruneArgBytes-3 bytes and "command: " takes 9 of
		// them: 138 bytes of filler put the token at offset 147. Redacting
		// the full value first turns the token into a 10-byte marker that
		// ends exactly at the cap, while cutting before redacting would
		// leave the first bytes of the token visible before the ellipsis.
		command := strings.Repeat("z", pruneArgBytes-22) + fakeGHPToken
		got := prunePlaceholderText("shell", map[string]any{"command": command}, "done")
		for _, fragment := range []string{"ghp_", "1234567890", "123456"} {
			if strings.Contains(got, fragment) {
				t.Errorf("the placeholder keeps a fragment %q of a secret across the cap:\n%s", fragment, got)
			}
		}
		if !strings.Contains(got, "[REDACTED]") {
			t.Errorf("the placeholder does not carry the redaction marker:\n%s", got)
		}
	})

	t.Run("result text edges", func(t *testing.T) {
		text := "first line " + fakeGHPToken + "\nmiddle\nlast line " + fakeBearerToken
		got := prunePlaceholderText("shell", map[string]any{"command": "cat out"}, text)
		for _, secret := range []string{fakeGHPToken, fakeBearerToken, "ghp_", "Bearer " + "abcdefghij"} {
			if strings.Contains(got, secret) {
				t.Errorf("the placeholder keeps a fragment of the result secret %q:\n%s", secret, got)
			}
		}
		if !strings.Contains(got, "[REDACTED]") {
			t.Errorf("the placeholder does not redact the result edges:\n%s", got)
		}
	})

	t.Run("secret at the edge line cap", func(t *testing.T) {
		// The kept line body is pruneLineBytes-3 bytes; 112 bytes of filler
		// leave the first five bytes of the token (ghp_) inside the cap if
		// the line were cut before redaction.
		text := strings.Repeat("w", pruneLineBytes-8) + fakeGHPToken
		got := prunePlaceholderText("shell", map[string]any{}, text)
		if strings.Contains(got, "ghp_") || strings.Contains(got, "1234567890") {
			t.Errorf("the placeholder keeps a fragment of an edge secret:\n%s", got)
		}
	})

	t.Run("file paths and patch paths", func(t *testing.T) {
		got := prunePlaceholderText("read_file", map[string]any{"path": "notes/" + fakeGHPToken + ".md"}, "body")
		if strings.Contains(got, "ghp_") {
			t.Errorf("the placeholder leaks a credential in path: %s", got)
		}
		got = prunePlaceholderText("apply_patch", map[string]any{
			"patch": "*** Begin Patch\n*** Update File: " + fakeGHPToken + ".go\n@@\n-a\n+b\n*** End Patch",
		}, "M file")
		if strings.Contains(got, "ghp_") {
			t.Errorf("the placeholder leaks a credential in a patch path: %s", got)
		}
	})
}

func TestPruneInFlightPathsResolveAgainstWorkDir(t *testing.T) {
	work := t.TempDir()
	absX := filepath.Join(work, "src", "x.go")
	otherAbs := filepath.Join(work, "other", "y.go")

	readText := "read-first\n" + strings.Repeat("r", 5000) + "\nread-last"
	otherText := "other-first\n" + strings.Repeat("o", 5000) + "\nother-last"

	cases := []struct {
		name      string
		editPath  string
		readName  string
		readInput map[string]any
		wantKept  bool
	}{
		{
			name:      "relative edit preserves an absolute read",
			editPath:  "src/x.go",
			readName:  "read_file",
			readInput: map[string]any{"path": absX},
			wantKept:  true,
		},
		{
			name:      "absolute edit preserves a relative read",
			editPath:  absX,
			readName:  "read_file",
			readInput: map[string]any{"path": "src/x.go"},
			wantKept:  true,
		},
		{
			name:      "grep of the project root preserves",
			editPath:  "src/x.go",
			readName:  "grep",
			readInput: map[string]any{"path": "."},
			wantKept:  true,
		},
		{
			name:      "grep without a path reads the working directory",
			editPath:  "src/x.go",
			readName:  "grep",
			readInput: map[string]any{"query": "x"},
			wantKept:  true,
		},
		{
			name:      "grep of a parent directory preserves",
			editPath:  "src/x.go",
			readName:  "grep",
			readInput: map[string]any{"path": "src"},
			wantKept:  true,
		},
		{
			name:      "grep of an unrelated directory does not preserve",
			editPath:  "src/x.go",
			readName:  "grep",
			readInput: map[string]any{"path": "other"},
			wantKept:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old := buildPruneTurns(
				[]pruneItem{
					{id: "w1", name: "write_file", input: map[string]any{"path": tc.editPath}, text: "wrote"},
					{id: "r1", name: tc.readName, input: tc.readInput, text: readText},
					{id: "r2", name: "read_file", input: map[string]any{"path": otherAbs}, text: otherText},
				},
				pressureOldTurn(5, "fill"),
				[]pruneItem{{id: "latest-1", name: "read_file", input: map[string]any{"path": "latest.go"}, text: pressureLarge}},
			)

			keep := inFlightPaths(old, work)
			after := pruneToolResults(old, keep, work)
			byID := make(map[string]string)
			for _, block := range pruneResultBlocks(after) {
				byID[block.ToolUseID] = block.Text
			}

			if tc.wantKept {
				if byID["r1"] != readText {
					t.Errorf("the read in flight was pruned:\n%s", byID["r1"])
				}
			} else if !strings.HasPrefix(byID["r1"], "[tool result from grep pruned (") {
				t.Errorf("the unrelated grep result was not pruned: %q", byID["r1"])
			}
			if !strings.HasPrefix(byID["r2"], "[tool result from read_file pruned (") {
				t.Errorf("the read of an unrelated file was not pruned: %q", byID["r2"])
			}
		})
	}
}

func TestPrunePlaceholderCapsAndCollapses(t *testing.T) {
	t.Run("long tool name is capped", func(t *testing.T) {
		got := prunePlaceholderText(strings.Repeat("t", 200), nil, "body")
		first := strings.SplitN(got, "\n", 2)[0]
		if strings.Contains(first, strings.Repeat("t", toolNameMaxBytes+1)) {
			t.Errorf("the tool name is not capped: %q", first)
		}
		if !strings.Contains(first, "…") {
			t.Errorf("the capped tool name does not announce the cut: %q", first)
		}
	})

	t.Run("grep pattern is summarized", func(t *testing.T) {
		got := prunePlaceholderText("grep", map[string]any{"path": "src", "pattern": "needle"}, "match")
		if !strings.Contains(got, "path: src; pattern: needle") {
			t.Errorf("the placeholder does not summarize the grep pattern: %s", got)
		}
	})

	t.Run("command is collapsed to one line", func(t *testing.T) {
		got := prunePlaceholderText("shell", map[string]any{"command": "go test " + "\\" + "\n\t  ./...\n echo done"}, "ok")
		first := strings.SplitN(got, "\n", 2)[0]
		if !strings.Contains(first, "command: go test \\ ./... echo done") {
			t.Errorf("the command summary is not collapsed: %q", first)
		}
	})
}

func TestPatchPathsAreCapped(t *testing.T) {
	var b strings.Builder
	b.WriteString("*** Begin Patch\n")
	for i := 0; i < pruneMaxPatchPaths+40; i++ {
		fmt.Fprintf(&b, "*** Add File: file%03d.go\n+package p\n", i)
	}
	b.WriteString("*** End Patch\n")

	paths := patchPaths(b.String())
	if len(paths) != pruneMaxPatchPaths {
		t.Fatalf("patchPaths returned %d paths, want %d", len(paths), pruneMaxPatchPaths)
	}
	if paths[0] != "file000.go" || paths[len(paths)-1] != fmt.Sprintf("file%03d.go", pruneMaxPatchPaths-1) {
		t.Errorf("capped paths = %q ... %q", paths[0], paths[len(paths)-1])
	}
}

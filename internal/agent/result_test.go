package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

func TestBoundToolResultCapsAndAnnounces(t *testing.T) {
	cases := []struct {
		name       string
		output     string
		limit      int
		wantKept   string
		wantMarker string
	}{
		{
			name:       "keeps the head and the tail",
			output:     strings.Repeat("H", 13) + strings.Repeat("M", 80) + strings.Repeat("T", 7),
			limit:      20,
			wantKept:   strings.Repeat("H", 13) + "\n… [truncated 80 bytes, middle omitted]\n" + strings.Repeat("T", 7),
			wantMarker: "truncated 80 bytes, middle omitted",
		},
		{
			name:       "a limit of one keeps the tail",
			output:     "abc",
			limit:      1,
			wantKept:   "\n… [truncated 2 bytes, middle omitted]\nc",
			wantMarker: "truncated 2 bytes, middle omitted",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := boundToolResult(tc.output, tc.limit)
			if got != tc.wantKept {
				t.Fatalf("boundToolResult = %q, want %q", got, tc.wantKept)
			}
			if !strings.Contains(got, tc.wantMarker) {
				t.Errorf("the result does not announce its cut: %q", got)
			}
		})
	}
}

func TestBoundToolResultDoesNotSplitUTF8(t *testing.T) {
	// At limit 8 the head cuts at byte 5 and the tail starts at byte 37 of a
	// 40-byte run of two-byte runes: both cuts fall inside a rune.
	got := boundToolResult(strings.Repeat("é", 20), 8)
	if !strings.Contains(got, "truncated 34 bytes, middle omitted") {
		t.Fatalf("the result was not cut as expected: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("the cut left invalid UTF-8: %q", got)
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("the cut split a rune: %q", got)
	}
	if !strings.HasPrefix(got, "éé") {
		t.Errorf("the head is %q, want two whole runes", got[:8])
	}
	if !strings.HasSuffix(got, "é") {
		t.Errorf("the tail does not end with one whole rune: %q", got)
	}
}

func TestBoundToolResultInvalidUTF8InMiddleDoesNotGutSegments(t *testing.T) {
	// The head cut is 200 bytes and the tail cut is 100 bytes at limit 300.
	// Both segments carry invalid bytes in the middle of valid text: one
	// sanitization pass drops only the invalid bytes, keeping the valid text
	// on both sides instead of stripping back to the nearest clean edge.
	headRaw := strings.Repeat("H", 10) + "\xff\xfe" + strings.Repeat("K", 188)
	tailRaw := strings.Repeat("T", 45) + strings.Repeat("U", 45) + "\xff" + "TAIL-END!"
	output := headRaw + strings.Repeat("M", 64*1024) + tailRaw
	if len(headRaw) != 200 || len(tailRaw) != 100 {
		t.Fatalf("test segments are %d/%d bytes, want 200/100", len(headRaw), len(tailRaw))
	}

	got := boundToolResult(output, 300)

	if !utf8.ValidString(got) {
		t.Errorf("the result is not valid UTF-8")
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("the result carries a replacement rune")
	}
	if !strings.Contains(got, "truncated") {
		t.Errorf("the result was not cut: %q", got)
	}
	wantHead := strings.Repeat("H", 10) + strings.Repeat("K", 188)
	if !strings.HasPrefix(got, wantHead) {
		t.Errorf("the head lost valid text around the invalid bytes: %q", got[:min(len(got), 40)])
	}
	wantTail := strings.Repeat("T", 45) + strings.Repeat("U", 45) + "TAIL-END!"
	if !strings.HasSuffix(got, wantTail) {
		t.Errorf("the tail lost valid text around the invalid bytes: %q", got[max(0, len(got)-40):])
	}
}

// diffRecordingSink captures the output the loop hands the sink.
type diffRecordingSink struct{ outputs []string }

func (s *diffRecordingSink) TextDelta(string)                                 {}
func (s *diffRecordingSink) ToolCallStarted(string, string)                   {}
func (s *diffRecordingSink) ToolCallDelta(string, string)                     {}
func (s *diffRecordingSink) ToolCallCompleted(string, string, map[string]any) {}
func (s *diffRecordingSink) TokenUsage(provider.Usage)                        {}
func (s *diffRecordingSink) ToolResult(id, name, output string, isError bool) {
	s.outputs = append(s.outputs, output)
}

// TestTheDiffStaysOutOfTheModelResult pins the Tier 1 diet: a
// file-changing result's diff reaches the sink (the TUI) but not the
// message the model reads, and the marker never shows either side.
func TestTheDiffStaysOutOfTheModelResult(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	raw, err := tools.NewWriteFile(tools.WithWorkDir(dir)).Run(context.Background(), map[string]any{
		"path": path, "content": "first line\nsecond line\n",
	})
	if err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if !strings.Contains(raw, "+first line") {
		t.Fatalf("the raw tool result carries no diff to split: %q", raw)
	}

	sink := &diffRecordingSink{}
	loop := &Loop{
		maxResultBytes: 64 * 1024,
		loopDeps:       loopDeps{sink: sink},
		tools:          tools.NewRegistry(tools.NewWriteFile(tools.WithWorkDir(dir))),
	}
	msg := loop.result(provider.Content{ID: "1", Name: "write_file"}, raw, false)
	if len(msg.Content) != 1 {
		t.Fatalf("the result has %d blocks, want 1", len(msg.Content))
	}
	modelText := msg.Content[0].Text
	if strings.Contains(modelText, "+first line") || strings.Contains(modelText, "benett:tui-diff") {
		t.Errorf("the model result carries the diff: %q", modelText)
	}
	if !strings.HasPrefix(modelText, "wrote ") {
		t.Errorf("the model result lost its summary line: %q", modelText)
	}
	if len(sink.outputs) != 1 {
		t.Fatalf("the sink saw %d results, want 1", len(sink.outputs))
	}
	if !strings.Contains(sink.outputs[0], "+first line") {
		t.Errorf("the sink (the TUI) lost the diff: %q", sink.outputs[0])
	}
	if strings.Contains(sink.outputs[0], "benett:tui-diff") {
		t.Errorf("the sink shows the split marker: %q", sink.outputs[0])
	}
}

// TestMarkerTextInArbitraryOutputIsNotSplit pins the capability
// gate: marker-shaped text inside a non-diff-producing tool's
// output is data and reaches the model untouched.
func TestMarkerTextInArbitraryOutputIsNotSplit(t *testing.T) {
	sink := &diffRecordingSink{}
	loop := &Loop{
		maxResultBytes: 64 * 1024,
		loopDeps:       loopDeps{sink: sink},
		tools:          tools.NewRegistry(&fakeTool{name: "echoer"}),
	}
	raw := "before\n\n<<benett:tui-diff>>\nafter"
	msg := loop.result(provider.Content{ID: "1", Name: "echoer"}, raw, false)
	if len(msg.Content) != 1 || msg.Content[0].Text != raw {
		t.Errorf("model text = %+v, want the marker text untouched", msg.Content)
	}
	if len(sink.outputs) != 1 || sink.outputs[0] != raw {
		t.Errorf("sink output = %v, want the raw text", sink.outputs)
	}
}

func TestTheLoopUsesTheResultCap(t *testing.T) {
	loop := &Loop{maxResultBytes: 12}
	msg := loop.result(provider.Content{ID: "1", Name: "tool"}, "0123456789abcdef", false)
	if len(msg.Content) != 1 {
		t.Fatalf("the result has %d blocks, want 1", len(msg.Content))
	}
	if !strings.Contains(msg.Content[0].Text, "truncated") {
		t.Errorf("the loop did not cap the result: %q", msg.Content[0].Text)
	}
}

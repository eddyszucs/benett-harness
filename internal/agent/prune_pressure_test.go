package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// pressureLarge is one old large result for the pruning pressure tests.
var pressureLarge = strings.Repeat("x", 5000)

// pressureOldTurn builds a turn of read_file calls over unrelated files.
func pressureOldTurn(count int, prefix string) []pruneItem {
	items := make([]pruneItem, count)
	for i := range items {
		items[i] = pruneItem{
			id:    fmt.Sprintf("%s-%d", prefix, i+1),
			name:  "read_file",
			input: map[string]any{"path": fmt.Sprintf("%s%d.go", prefix, i+1)},
			text:  pressureLarge,
		}
	}
	return items
}

// pressureMessages returns a conversation with one old turn of read results
// and one latest turn, so the old results are candidates for pruning.
func pressureMessages() []provider.Message {
	return buildPruneTurns(
		pressureOldTurn(8, "old"),
		[]pruneItem{{id: "latest-1", name: "read_file", input: map[string]any{"path": "latest.go"}, text: pressureLarge}},
	)
}

// pressureLoop builds a loop with the given measured context and scripted
// provider.
func pressureLoop(prov provider.Provider, contextWindow int, threshold float64, keepTail, contextTokens int) *Loop {
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       contextWindow,
		CompactionThreshold: threshold,
		KeepTail:            keepTail,
	})
	loop.usage.contextTokens = contextTokens
	return loop
}

func TestPruneOnlyUnderContextPressure(t *testing.T) {
	old := pressureMessages()

	t.Run("below the prune gate leaves old results byte-identical", func(t *testing.T) {
		// window 1000, threshold 0.5, prune ratio 0.75: the gate is 375.
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse("done"), 100, 10),
		}}
		loop := pressureLoop(prov, 1000, 0.5, 1, 374)
		loop.Restore(History{Messages: old, ContextTokens: 374})

		if _, err := loop.Run(context.Background(), "next"); err != nil {
			t.Fatalf("Run: %v", err)
		}

		req := prov.requests[0]
		blocks := pruneResultBlocks(req.Messages)
		want := pruneResultBlocks(old)
		if len(blocks) != len(want) {
			t.Fatalf("result count = %d, want %d", len(blocks), len(want))
		}
		for i := range want {
			if blocks[i].Text != want[i].Text {
				t.Errorf("result %d changed below the prune gate: %q", i, blocks[i].Text)
			}
		}
	})

	t.Run("between prune gate and compaction threshold prunes unrelated results only", func(t *testing.T) {
		// Context 400 is at or above the prune gate (375) and below the
		// compaction threshold (500): no summary, but pruning runs.
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse("done"), 100, 10),
		}}
		loop := pressureLoop(prov, 1000, 0.5, 1, 400)

		large := pressureLarge
		hotRead := "hot-first\n" + strings.Repeat("h", 5000) + "\nhot-last"
		coldRead := "cold-first\n" + strings.Repeat("c", 5000) + "\ncold-last"
		old := buildPruneTurns(
			[]pruneItem{
				{id: "w1", name: "write_file", input: map[string]any{"path": "hot.go"}, text: "wrote hot.go (10 bytes)"},
				{id: "r1", name: "read_file", input: map[string]any{"path": "hot.go"}, text: hotRead},
				{id: "r2", name: "read_file", input: map[string]any{"path": "cold.go"}, text: coldRead},
			},
			pressureOldTurn(5, "fill"),
			[]pruneItem{{id: "latest-1", name: "read_file", input: map[string]any{"path": "latest.go"}, text: large}},
		)
		loop.Restore(History{Messages: old, ContextTokens: 400})

		if _, err := loop.Run(context.Background(), "next"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 0 {
			t.Fatalf("the conversation was compacted %d times, want none", got)
		}

		blocks := pruneResultBlocks(prov.requests[0].Messages)
		byID := make(map[string]string, len(blocks))
		for _, block := range blocks {
			byID[block.ToolUseID] = block.Text
		}
		if byID["r1"] != hotRead {
			t.Errorf("the read of the edited file was pruned:\n%s", byID["r1"])
		}
		cold := byID["r2"]
		if !strings.HasPrefix(cold, "[tool result from read_file pruned (") {
			t.Errorf("the unrelated read was not pruned: %q", cold)
		}
		for _, want := range []string{"path: cold.go", "first line: cold-first", "last line: cold-last"} {
			if !strings.Contains(cold, want) {
				t.Errorf("pruned result %q does not carry %q", cold, want)
			}
		}
		if byID["latest-1"] != large {
			t.Error("the latest turn result was pruned, want it whole")
		}
	})

	t.Run("unmeasured context never prunes", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse("done"), 100, 10),
		}}
		loop := pressureLoop(prov, 1000, 0.5, 1, 0)
		loop.Restore(History{Messages: old, ContextTokens: 0})

		if _, err := loop.Run(context.Background(), "next"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		blocks := pruneResultBlocks(prov.requests[0].Messages)
		want := pruneResultBlocks(old)
		for i := range want {
			if blocks[i].Text != want[i].Text {
				t.Errorf("result %d changed without a measured context: %q", i, blocks[i].Text)
			}
		}
	})

	t.Run("no context window never prunes", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse("done"), 100, 10),
		}}
		loop := pressureLoop(prov, 0, 0.5, 1, 900)
		loop.Restore(History{Messages: old, ContextTokens: 900})

		if _, err := loop.Run(context.Background(), "next"); err != nil {
			t.Fatalf("Run: %v", err)
		}
		blocks := pruneResultBlocks(prov.requests[0].Messages)
		want := pruneResultBlocks(old)
		for i := range want {
			if blocks[i].Text != want[i].Text {
				t.Errorf("result %d changed without a window: %q", i, blocks[i].Text)
			}
		}
	})
}

func TestThePruneGateBoundary(t *testing.T) {
	cases := []struct {
		name          string
		window        int
		contextTokens int
		want          bool
	}{
		{name: "one token below the gate", window: 1000, contextTokens: 374, want: false},
		{name: "exactly at the gate", window: 1000, contextTokens: 375, want: true},
		{name: "above the gate", window: 1000, contextTokens: 376, want: true},
		{name: "unmeasured context", window: 1000, contextTokens: 0, want: false},
		{name: "no context window", window: 0, contextTokens: 900, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := pressureLoop(&scriptedProvider{}, tc.window, 0.5, 1, tc.contextTokens)
			if got := loop.shouldPrune(tc.window); got != tc.want {
				t.Errorf("shouldPrune(%d) with %d tokens = %v, want %v",
					tc.window, tc.contextTokens, got, tc.want)
			}
		})
	}
}

// seededTailConversation returns the crafted conversation whose head holds
// the tool_use calls and whose tail holds six old large results without a
// tool_use of their own. Pruning would rewrite the first tail result if it
// ran with a stale measurement.
func seededTailConversation() []provider.Message {
	var uses, oldResults, tailResults []provider.Content
	for i := 1; i <= 12; i++ {
		id := fmt.Sprintf("u%d", i)
		uses = append(uses, provider.Content{
			Type:  provider.BlockToolUse,
			ID:    id,
			Name:  "read_file",
			Input: map[string]any{"path": fmt.Sprintf("f%d.go", i)},
		})
		result := provider.Content{
			Type:      provider.BlockToolResult,
			ToolUseID: id,
			Text:      pressureLarge,
		}
		if i <= 6 {
			oldResults = append(oldResults, result)
		} else {
			tailResults = append(tailResults, result)
		}
	}

	var seeded []provider.Message
	seeded = append(seeded, provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: "old task"}},
	})
	seeded = append(seeded, provider.Message{Role: provider.RoleAssistant, Content: uses})
	for _, result := range oldResults {
		seeded = append(seeded, provider.Message{Role: provider.RoleTool, Content: []provider.Content{result}})
	}
	seeded = append(seeded, provider.Message{
		Role:    provider.RoleAssistant,
		Content: []provider.Content{{Type: provider.BlockText, Text: "still working"}},
	})
	for _, result := range tailResults {
		seeded = append(seeded, provider.Message{Role: provider.RoleTool, Content: []provider.Content{result}})
	}
	return seeded
}

func TestManualCompactionClearsTheMeasurementUntilTheNextCall(t *testing.T) {
	seeded := seededTailConversation()
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("done"), 600, 10),
		withUsage(finalResponse("done again"), 200, 10),
	}}
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            2,
	})
	loop.Restore(History{Messages: seeded, ContextTokens: 600})

	replaced, _, err := loop.Compact(context.Background())
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if replaced == 0 {
		t.Fatal("Compact replaced no messages")
	}
	if got := loop.ContextTokens(); got != 0 {
		t.Fatalf("ContextTokens after manual compaction = %d, want 0 until the next measured call", got)
	}

	if _, err := loop.Run(context.Background(), "second task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("requests = %d, want 2 (the summary of Compact and the Run)", len(prov.requests))
	}
	blocks := pruneResultBlocks(prov.requests[1].Messages)
	if len(blocks) != 6 {
		t.Fatalf("the request after manual compaction carries %d results, want the 6 of the tail", len(blocks))
	}
	for i, block := range blocks {
		if block.Text != pressureLarge {
			t.Errorf("tail result %d was pruned with the stale measurement after manual compaction: %q", i, block.Text)
		}
	}

	// The measured response of that run (600 tokens) crosses the prune
	// gate, so the next run prunes the old tail result again.
	if _, err := loop.Run(context.Background(), "third task"); err != nil {
		t.Fatalf("third Run: %v", err)
	}
	blocks = pruneResultBlocks(prov.requests[2].Messages)
	if len(blocks) != 6 {
		t.Fatalf("the third request carries %d results, want 6", len(blocks))
	}
	if !strings.Contains(blocks[0].Text, "pruned (5000 bytes") {
		t.Errorf("the first old tail result was not pruned after a measured response crossed the gate: %q", blocks[0].Text)
	}
	for i := 1; i < len(blocks); i++ {
		if blocks[i].Text != pressureLarge {
			t.Errorf("recent tail result %d was pruned: %q", i, blocks[i].Text)
		}
	}
}

func TestAutoCompactionWithUnmeasuredUsageDoesNotPruneStale(t *testing.T) {
	unmeasured := finalResponse("done")
	unmeasured.Usage = provider.Usage{InputTokens: 200, OutputTokens: 10, Unmeasured: true}

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		unmeasured,
		withUsage(finalResponse("next done"), 100, 10),
	}}
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            2,
	})
	loop.Restore(History{Messages: seededTailConversation(), ContextTokens: 600})

	if _, err := loop.Run(context.Background(), "first task"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if got := len(summaryCalls(prov.requests)); got != 1 {
		t.Fatalf("auto compaction ran %d times, want 1", got)
	}
	if got := loop.ContextTokens(); got != 0 {
		t.Fatalf("ContextTokens after compaction and an unmeasured response = %d, want 0", got)
	}

	if _, err := loop.Run(context.Background(), "second task"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(prov.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(prov.requests))
	}
	blocks := pruneResultBlocks(prov.requests[2].Messages)
	if len(blocks) != 6 {
		t.Fatalf("the second request carries %d results, want the 6 of the tail", len(blocks))
	}
	for i, block := range blocks {
		if block.Text != pressureLarge {
			t.Errorf("tail result %d was pruned while the context was unmeasured: %q", i, block.Text)
		}
	}
}

func TestTheCompactingIterationDoesNotPruneTheTail(t *testing.T) {
	// The sequence is crafted so the kept tail holds old large results
	// whose tool_use messages stay in the head (no assistant tool_use
	// survives the split): without the skip, the stale context measurement
	// would prune the first of them on the iteration that just compacted.
	var uses, oldResults, tailResults []provider.Content
	for i := 1; i <= 12; i++ {
		id := fmt.Sprintf("u%d", i)
		uses = append(uses, provider.Content{
			Type:  provider.BlockToolUse,
			ID:    id,
			Name:  "read_file",
			Input: map[string]any{"path": fmt.Sprintf("f%d.go", i)},
		})
		needsToolResult := provider.Content{
			Type:      provider.BlockToolResult,
			ToolUseID: id,
			Text:      pressureLarge,
		}
		if i <= 6 {
			oldResults = append(oldResults, needsToolResult)
		} else {
			tailResults = append(tailResults, needsToolResult)
		}
	}

	var seeded []provider.Message
	seeded = append(seeded, provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: "old task"}},
	})
	seeded = append(seeded, provider.Message{Role: provider.RoleAssistant, Content: uses})
	for _, result := range oldResults {
		seeded = append(seeded, provider.Message{Role: provider.RoleTool, Content: []provider.Content{result}})
	}
	seeded = append(seeded, provider.Message{
		Role:    provider.RoleAssistant,
		Content: []provider.Content{{Type: provider.BlockText, Text: "still working"}},
	})
	for _, result := range tailResults {
		seeded = append(seeded, provider.Message{Role: provider.RoleTool, Content: []provider.Content{result}})
	}

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("done"), 100, 10),
	}}
	loop := pressureLoop(prov, 1000, 0.5, 2, 600)
	loop.Restore(History{Messages: seeded, ContextTokens: 600})

	if _, err := loop.Run(context.Background(), "next"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(summaryCalls(prov.requests)); got != 1 {
		t.Fatalf("the conversation was compacted %d times, want 1", got)
	}

	main := prov.requests[1]
	blocks := pruneResultBlocks(main.Messages)
	if len(blocks) != 6 {
		t.Fatalf("the compacted request carries %d results, want the 6 of the tail", len(blocks))
	}
	for i, block := range blocks {
		if block.Text != pressureLarge {
			t.Errorf("tail result %d was pruned on the compacting iteration: %q", i, block.Text)
		}
	}
}

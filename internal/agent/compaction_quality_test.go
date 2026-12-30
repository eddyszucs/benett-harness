package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// overflowOnceProvider rejects the first call whose system carries the
// compaction prompt with a context-overflow error, then answers headed
// summaries. It proves the summary call retries on a shortened fork.
type overflowOnceProvider struct {
	requests      []provider.Request
	overflowCalls int
}

func (p *overflowOnceProvider) Name() string { return "overflow-once" }

func (p *overflowOnceProvider) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if strings.Contains(req.System, "compacting") && p.overflowCalls == 0 {
		p.overflowCalls++
		return nil, errors.New("anthropic: prompt is too long: 900000 tokens > 200000 maximum")
	}
	return withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20), nil
}

func (p *overflowOnceProvider) ContextWindow(string) int { return 200000 }

// overflowMainProvider rejects its first (main) call as too large, then
// answers everything. It proves the reactive retry path.
type overflowMainProvider struct {
	requests []provider.Request
}

func (p *overflowMainProvider) Name() string { return "overflow-main" }

func (p *overflowMainProvider) Complete(_ context.Context, req provider.Request) (*provider.Response, error) {
	p.requests = append(p.requests, req)
	if strings.Contains(req.System, "compacting") {
		return withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20), nil
	}
	if len(p.requests) == 1 || (len(p.requests) == 2 && !strings.Contains(req.System, "compacting")) {
		return nil, errors.New("openai: context_length_exceeded: 413 request entity too large")
	}
	return withUsage(finalResponse("recovered"), 100, 10), nil
}

func (p *overflowMainProvider) ContextWindow(string) int { return 1000 }

// toolScriptTool is a minimal registry tool for fork-shape assertions.
type toolScriptTool struct{ name string }

func (t *toolScriptTool) Name() string           { return t.name }
func (t *toolScriptTool) Description() string    { return "scripted" }
func (t *toolScriptTool) Schema() map[string]any { return map[string]any{"type": "object"} }
func (t *toolScriptTool) Run(context.Context, map[string]any) (string, error) {
	return "ok", nil
}

// backgroundFake is a tool that also lists background jobs.
type backgroundFake struct{ toolScriptTool }

func (t *backgroundFake) BackgroundJobs() []tools.BackgroundJobView {
	return []tools.BackgroundJobView{
		{Handle: "shell_2", Running: false, Exit: 1},
		{Handle: "shell_1", Running: true},
	}
}

func sizedMessage(role provider.Role, text string) provider.Message {
	return provider.Message{Role: role, Content: []provider.Content{{Type: provider.BlockText, Text: text}}}
}

// TestReserveCeilingMath pins the reserve rule across window sizes and
// the explicit-fraction honor.
func TestReserveCeilingMath(t *testing.T) {
	cases := []struct {
		name     string
		window   int
		fraction float64
		want     int
	}{
		{name: "no window", window: 0, fraction: 0, want: 0},
		{name: "small window keeps half", window: 1000, fraction: 0, want: 500},
		{name: "32k window holds the minimum reserve", window: 32000, fraction: 0, want: 16000},
		{name: "100k window", window: 100000, fraction: 0, want: 84000},
		{name: "200k window holds fifteen percent", window: 200000, fraction: 0, want: 170000},
		{name: "1M window holds fifteen percent", window: 1000000, fraction: 0, want: 850000},
		{name: "explicit fraction honored", window: 1000, fraction: 0.5, want: 500},
		{name: "explicit legacy fraction honored", window: 200000, fraction: 0.7, want: 140000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := compactionCeiling(tc.window, tc.fraction); got != tc.want {
				t.Errorf("compactionCeiling(%d, %v) = %d, want %d", tc.window, tc.fraction, got, tc.want)
			}
		})
	}
}

// TestTokenTailBudgetAndCuts pins the token tail: walk backwards to the
// budget, never start at a tool result, never summarize away the
// unanswered prompt.
func TestTokenTailBudgetAndCuts(t *testing.T) {
	big := strings.Repeat("x", 200) // 50 estimated tokens + 4 overhead per message

	t.Run("budget keeps only the newest messages within it", func(t *testing.T) {
		loop := New(Options{Provider: &fakeProvider{}, KeepTailTokens: 60})
		for i := 0; i < 3; i++ {
			loop.messages = append(loop.messages,
				sizedMessage(provider.RoleUser, big),
				sizedMessage(provider.RoleAssistant, big))
		}
		// Each message estimates 54 tokens: one fits the 60 budget, the
		// second would cross it, so the tail is the newest message.
		if got, want := loop.splitPoint(), 5; got != want {
			t.Errorf("splitPoint = %d, want %d (newest message only)", got, want)
		}
	})

	t.Run("cut never lands on a tool result", func(t *testing.T) {
		loop := New(Options{Provider: &fakeProvider{}, KeepTailTokens: 70})
		loop.messages = []provider.Message{
			sizedMessage(provider.RoleUser, "task"),
			{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockToolUse, ID: "c1", Name: "read_file", Input: map[string]any{"path": "a.go"}}}},
			{Role: provider.RoleTool, Content: []provider.Content{{Type: provider.BlockToolResult, ToolUseID: "c1", Text: big}}},
			sizedMessage(provider.RoleAssistant, "done"),
		}
		// The token walk lands on the tool result ("done" plus the
		// 54-token result fit the 70 budget; the call before it does
		// not); the cut steps back to the call.
		split := loop.splitPoint()
		if split < len(loop.messages) && startsWithToolResult(loop.messages[split]) {
			t.Errorf("the tail starts with a tool result at %d", split)
		}
		if split != 1 {
			t.Errorf("splitPoint = %d, want 1 (the assistant call)", split)
		}
	})

	t.Run("the unanswered prompt is never summarized away", func(t *testing.T) {
		loop := New(Options{Provider: &fakeProvider{}, KeepTailTokens: 10})
		loop.messages = []provider.Message{
			sizedMessage(provider.RoleUser, "old task"),
			sizedMessage(provider.RoleAssistant, big),
			sizedMessage(provider.RoleUser, "the new prompt"),
		}
		if got, want := loop.splitPoint(), 2; got != want {
			t.Errorf("splitPoint = %d, want %d (the unanswered prompt kept)", got, want)
		}
	})

	t.Run("the tail budget scales to a small window", func(t *testing.T) {
		// Window 8,000: ceiling 4,000, tail budget a quarter of that
		// (1,000) — the default 20,000 would keep a 3,000-token tool
		// result and compaction could never fire.
		loop := New(Options{Provider: &fakeProvider{}, ContextWindow: 8000})
		loop.messages = []provider.Message{
			sizedMessage(provider.RoleUser, "task"),
			{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockToolUse, ID: "c1", Name: "read_file", Input: map[string]any{"path": "a.go"}}}},
			{Role: provider.RoleTool, Content: []provider.Content{{Type: provider.BlockToolResult, ToolUseID: "c1", Text: strings.Repeat("x", 12000)}}},
			sizedMessage(provider.RoleAssistant, "done"),
			sizedMessage(provider.RoleUser, "next"),
		}
		if got, want := loop.splitPoint(), 3; got != want {
			t.Errorf("splitPoint = %d, want %d (the small-window tail)", got, want)
		}
	})

	t.Run("an answered prompt may be summarized", func(t *testing.T) {
		loop := New(Options{Provider: &fakeProvider{}, KeepTail: 1})
		loop.messages = []provider.Message{
			sizedMessage(provider.RoleUser, "old task"),
			sizedMessage(provider.RoleAssistant, "old answer"),
		}
		if got, want := loop.splitPoint(), 1; got != want {
			t.Errorf("splitPoint = %d, want %d", got, want)
		}
	})
}

// TestReserveTriggerCrossesAtTheCeiling proves the default (reserve)
// trigger end to end: at the ceiling it compacts, below it does not.
func TestReserveTriggerCrossesAtTheCeiling(t *testing.T) {
	cases := []struct {
		name        string
		tokens      int
		wantSummary bool
	}{
		{name: "below the reserve ceiling", tokens: 169_000, wantSummary: false},
		{name: "at the reserve ceiling", tokens: 170_000, wantSummary: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			responses := []*provider.Response{withUsage(finalResponse("the first answer"), tc.tokens, 10)}
			if tc.wantSummary {
				responses = append(responses, withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20))
			}
			responses = append(responses, withUsage(finalResponse("the second answer"), 200, 10))
			prov := &scriptedProvider{responses: responses}
			loop := New(Options{
				Provider:      prov,
				Permission:    allowAll{},
				Model:         "test-model",
				ContextWindow: 200_000,
				KeepTail:      1,
			})
			if _, err := loop.Run(context.Background(), "the first task"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if _, err := loop.Run(context.Background(), "the second task"); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := len(summaryCalls(prov.requests)); tc.wantSummary && got != 1 {
				t.Errorf("summary calls = %d, want 1", got)
			}
			if !tc.wantSummary && len(summaryCalls(prov.requests)) != 0 {
				t.Errorf("summary calls = %d, want 0", len(summaryCalls(prov.requests)))
			}
		})
	}
}

// TestEstimateFallbackCompactsForUsageLessProvider: a provider that
// reports no usage never produced a measurement; once seen, the local
// estimate drives compaction.
func TestEstimateFallbackCompactsForUsageLessProvider(t *testing.T) {
	unmeasured := finalResponse("done")
	unmeasured.Usage = provider.Usage{InputTokens: 10, OutputTokens: 5, Unmeasured: true}
	prov := &scriptedProvider{responses: []*provider.Response{
		unmeasured,
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("done again"), 100, 10),
	}}
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
	})
	big := strings.Repeat("y", 4000)
	loop.Restore(History{Messages: []provider.Message{
		sizedMessage(provider.RoleUser, big),
		sizedMessage(provider.RoleAssistant, "old answer"),
	}, ContextTokens: 0})

	if _, err := loop.Run(context.Background(), "first task"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if got := len(summaryCalls(prov.requests)); got != 0 {
		t.Fatalf("compaction before the provider was seen unmeasured: %d, want 0", got)
	}
	if _, err := loop.Run(context.Background(), "second task"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := len(summaryCalls(prov.requests)); got != 1 {
		t.Fatalf("estimate-driven compaction ran %d times, want 1", got)
	}
}

// TestSummaryForkShapeAndFocus pins the forked summary call: parent
// system blocks first, compaction template last, the conversation as the
// structured prefix, the parent's tools, the focus in the instruction.
func TestSummaryForkShapeAndFocus(t *testing.T) {
	registry := tools.NewRegistry(&toolScriptTool{name: "read_file"})
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
	}}
	loop := New(Options{
		Provider:     prov,
		Tools:        registry,
		Model:        "test-model",
		SystemBlocks: []provider.SystemBlock{{Text: "parent rules", Cacheable: true}},
		KeepTail:     1,
	})
	loop.messages = compactConversation()

	if _, _, err := loop.CompactWithFocus(context.Background(), "preserve the rollout plan"); err != nil {
		t.Fatalf("CompactWithFocus: %v", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("the provider was called %d times, want 1", len(prov.requests))
	}
	req := prov.requests[0]
	if len(req.SystemBlocks) != 2 || req.SystemBlocks[0].Text != "parent rules" || !strings.Contains(req.SystemBlocks[1].Text, "compacting") {
		t.Errorf("system blocks = %+v, want parent first, compaction template last", req.SystemBlocks)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "read_file" {
		t.Errorf("the fork carries %d tools, want the parent's read_file", len(req.Tools))
	}
	if req.MaxTokens != summaryMaxTokens {
		t.Errorf("MaxTokens = %d, want the reserved %d", req.MaxTokens, summaryMaxTokens)
	}
	if req.Effort != "none" {
		t.Errorf("Effort = %q, want thinking off (%q)", req.Effort, "none")
	}
	// Structured prefix: the three head messages verbatim, then the
	// closing instruction carrying the focus.
	if len(req.Messages) != 4 {
		t.Fatalf("the fork carries %d messages, want 3 head + instruction", len(req.Messages))
	}
	for i := 0; i < 3; i++ {
		if req.Messages[i].Text() != compactConversation()[i].Text() {
			t.Errorf("fork message %d = %q, want the head message verbatim", i, req.Messages[i].Text())
		}
	}
	last := req.Messages[3].Text()
	if !strings.Contains(last, "preserve the rollout plan") {
		t.Errorf("the instruction = %q, want the focus", last)
	}
	if !strings.Contains(last, "Do not call") {
		t.Errorf("the instruction = %q, want the no-tools trailer", last)
	}
	// The stored conversation is untouched by the fork until the swap.
	if got := len(loop.Messages()); got != 2 {
		t.Errorf("the conversation holds %d messages after compaction, want 2", got)
	}
}

// TestHeadingNudgeRetry: a malformed summary earns exactly one nudge
// retry; a second malformed reply fails the compaction, not the session
// history (which stays uncompacted).
func TestHeadingNudgeRetry(t *testing.T) {
	t.Run("one nudge recovers", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse("no headings here"), 100, 20),
			withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		}}
		loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
		loop.messages = compactConversation()
		if _, _, err := loop.Compact(context.Background()); err != nil {
			t.Fatalf("Compact: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 2 {
			t.Fatalf("summary calls = %d, want 2 (primary + nudge)", got)
		}
		nudge := prov.requests[1].Messages[len(prov.requests[1].Messages)-1].Text()
		if !strings.Contains(nudge, "missing required headings") {
			t.Errorf("the nudge = %q, want it to name the missing headings", nudge)
		}
	})

	t.Run("second malformed reply fails", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse("still no headings"), 100, 20),
			withUsage(finalResponse("and still none"), 100, 20),
		}}
		loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
		loop.messages = compactConversation()
		_, _, err := loop.Compact(context.Background())
		if err == nil {
			t.Fatal("Compact succeeded on two malformed summaries")
		}
		if !strings.Contains(err.Error(), "missing required headings") {
			t.Errorf("error = %q, want the missing headings named", err)
		}
		if got := len(loop.Messages()); got != 4 {
			t.Errorf("the conversation holds %d messages, want the 4 unchanged", got)
		}
	})
}

// TestSummaryOverflowDropsOldestGroup: when the summary request itself
// overflows, the oldest round group is dropped whole and retried.
func TestSummaryOverflowDropsOldestGroup(t *testing.T) {
	prov := &overflowOnceProvider{}
	loop := New(Options{
		Provider: prov,
		Model:    "test-model",
		KeepTail: 1,
	})
	loop.messages = []provider.Message{
		sizedMessage(provider.RoleUser, "first task"),
		sizedMessage(provider.RoleAssistant, "first answer"),
		sizedMessage(provider.RoleUser, "second task"),
		sizedMessage(provider.RoleAssistant, "second answer"),
		sizedMessage(provider.RoleAssistant, "tail answer"),
	}
	if _, _, err := loop.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	var summaryReqs []provider.Request
	for _, req := range prov.requests {
		if strings.Contains(req.System, "compacting") {
			summaryReqs = append(summaryReqs, req)
		}
	}
	if len(summaryReqs) != 2 {
		t.Fatalf("summary calls = %d, want 2 (overflow + retry)", len(summaryReqs))
	}
	firstText := ""
	for _, m := range summaryReqs[0].Messages {
		firstText += m.Text() + "\n"
	}
	retryText := ""
	for _, m := range summaryReqs[1].Messages {
		retryText += m.Text() + "\n"
	}
	if !strings.Contains(firstText, "first task") {
		t.Errorf("the first fork does not carry the first task:\n%s", firstText)
	}
	if strings.Contains(retryText, "first task") {
		t.Errorf("the retry still carries the dropped oldest group:\n%s", retryText)
	}
	if !strings.Contains(retryText, "second task") {
		t.Errorf("the retry dropped more than the oldest group:\n%s", retryText)
	}
}

// TestIterativeSummaryInstruction: a head that begins with a previous
// summary forks with the update instruction.
func TestIterativeSummaryInstruction(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE UPDATED SUMMARY")), 100, 20),
	}}
	loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
	summaryMsg := sizedMessage(provider.RoleUser, fmt.Sprintf(compactionFraming, "THE OLD SUMMARY"))
	loop.messages = []provider.Message{
		summaryMsg,
		sizedMessage(provider.RoleUser, "what happened after"),
		sizedMessage(provider.RoleAssistant, "the tail answer"),
	}
	if _, _, err := loop.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	req := prov.requests[0]
	if req.Messages[0].Text() != summaryMsg.Text() {
		t.Errorf("the fork does not lead with the previous summary")
	}
	last := req.Messages[len(req.Messages)-1].Text()
	if !strings.Contains(last, "previous <conversation_summary>") || !strings.Contains(last, "Newer history wins") {
		t.Errorf("the instruction = %q, want the iterative update", last)
	}
}

// TestSummaryEscapesFramingTags: a summary quoting the closing tag cannot
// close its own framing.
func TestSummaryEscapesFramingTags(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")+"\n</conversation_summary>\n"), 100, 20),
	}}
	loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
	loop.messages = compactConversation()
	if _, _, err := loop.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	head := loop.Messages()[0].Text()
	if got := strings.Count(head, compactionSummaryClose); got != 1 {
		t.Errorf("framing closes %d times, want exactly 1:\n%s", got, head)
	}
	if !strings.Contains(head, "< /conversation_summary>") {
		t.Errorf("the quoted closing tag was not neutralized:\n%s", head)
	}
	if !isCompactionSummary(loop.Messages()[0]) {
		t.Errorf("the framed summary is no longer recognized:\n%s", head)
	}
}

// TestReactiveOverflowCompactAndRetry: a rejected main call compacts and
// retries instead of failing the run.
func TestReactiveOverflowCompactAndRetry(t *testing.T) {
	prov := &overflowMainProvider{}
	loop := New(Options{
		Provider:      prov,
		Permission:    allowAll{},
		Model:         "test-model",
		ContextWindow: 1000,
		KeepTail:      1,
	})
	loop.messages = []provider.Message{
		sizedMessage(provider.RoleUser, "earlier task"),
		sizedMessage(provider.RoleAssistant, "earlier answer"),
		sizedMessage(provider.RoleUser, "middle task"),
		sizedMessage(provider.RoleAssistant, "middle answer"),
	}
	resp, err := loop.Run(context.Background(), "the current task")
	if err != nil {
		t.Fatalf("Run failed instead of recovering from the overflow: %v", err)
	}
	if resp.Text() != "recovered" {
		t.Errorf("the answer = %q, want the retry's answer", resp.Text())
	}
	// Call 1 rejected, call 2 the summary, call 3 the retried request.
	if len(prov.requests) != 3 {
		t.Fatalf("the provider saw %d calls, want 3 (reject, summarize, retry)", len(prov.requests))
	}
	if !strings.Contains(prov.requests[1].System, "compacting") {
		t.Errorf("call 2 was not the summary call")
	}
	if got := loop.Messages()[0].Text(); !strings.Contains(got, "THE SUMMARY") {
		t.Errorf("the stored head = %q, want the compaction summary", got)
	}
}

// TestShrinkLadderDropsOldestKeepsNewest unit-pins the ladder's shrink:
// oldest groups go whole, the newest exchange survives unclipped.
func TestShrinkLadderDropsOldestKeepsNewest(t *testing.T) {
	big := strings.Repeat("z", 4000)
	messages := []provider.Message{
		sizedMessage(provider.RoleUser, "oldest task "+big),
		sizedMessage(provider.RoleAssistant, "oldest answer"),
		{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockToolUse, ID: "c1", Name: "read_file", Input: map[string]any{"path": "a.go"}}}},
		{Role: provider.RoleTool, Content: []provider.Content{{Type: provider.BlockToolResult, ToolUseID: "c1", Text: big}}},
		sizedMessage(provider.RoleUser, "the newest prompt"),
		sizedMessage(provider.RoleAssistant, "the newest answer"),
	}
	size := provider.EstimateMessagesTokens(messages)
	shrunk := shrinkMessagesToFit(messages, size, size/4)
	var texts []string
	for _, m := range shrunk {
		texts = append(texts, m.Text())
	}
	joined := strings.Join(texts, "\n")
	if strings.Contains(joined, "oldest task") {
		t.Errorf("the oldest group survived the shrink:\n%s", joined)
	}
	if !strings.Contains(joined, "the newest prompt") || !strings.Contains(joined, "the newest answer") {
		t.Errorf("the newest exchange did not survive whole:\n%s", joined)
	}
	if len(shrunk) > 0 && startsWithToolResult(shrunk[0]) {
		t.Errorf("the shrunk request starts with a tool result")
	}
}

// TestCircuitBreakerTrips: three consecutive failures trip the breaker,
// auto-compaction stops with a diagnostic, and a manual /compact still
// works and resets it. Rapid refills trip it too.
func TestCircuitBreakerTrips(t *testing.T) {
	t.Run("three consecutive failures", func(t *testing.T) {
		loop := New(Options{Provider: &fakeProvider{}, Model: "test-model", KeepTail: 1})
		loop.messages = compactConversation()
		for i := 0; i < 3; i++ {
			loop.recordCompactionFailure()
		}
		loop.usage.mu.Lock()
		tripped := loop.usage.breakerTripped
		loop.usage.mu.Unlock()
		if !tripped {
			t.Fatal("the breaker did not trip after three consecutive failures")
		}
		if got := loop.ContextBreakdown(); !strings.Contains(got, "circuit breaker tripped") {
			t.Errorf("the breakdown does not report the tripped breaker:\n%s", got)
		}
	})

	t.Run("rapid refills", func(t *testing.T) {
		prov := &scriptedProvider{}
		loop := New(Options{
			Provider:            prov,
			Permission:          allowAll{},
			Model:               "test-model",
			ContextWindow:       1000,
			CompactionThreshold: 0.5,
			KeepTail:            1,
		})
		loop.messages = compactConversation()
		loop.usage.mu.Lock()
		loop.usage.contextTokens = 600
		loop.usage.lastCompaction = 100
		loop.usage.responsesSinceCompaction = 2
		loop.usage.rapidRefills = 2
		loop.usage.anchor = len(loop.messages)
		loop.usage.mu.Unlock()

		compacted, err := loop.compactIfNeeded(context.Background(), "test-model", 1000)
		if err != nil {
			t.Fatalf("compactIfNeeded: %v", err)
		}
		if compacted {
			t.Error("auto-compaction ran on the third rapid refill")
		}
		loop.usage.mu.Lock()
		tripped := loop.usage.breakerTripped
		loop.usage.mu.Unlock()
		if !tripped {
			t.Fatal("the breaker did not trip on the third rapid refill")
		}
		if len(prov.requests) != 0 {
			t.Errorf("the provider was called %d times after the trip, want none", len(prov.requests))
		}
	})

	t.Run("manual compaction resets a tripped breaker", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		}}
		loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
		loop.messages = compactConversation()
		for i := 0; i < 3; i++ {
			loop.recordCompactionFailure()
		}
		if _, _, err := loop.Compact(context.Background()); err != nil {
			t.Fatalf("manual Compact after the trip: %v", err)
		}
		loop.usage.mu.Lock()
		tripped := loop.usage.breakerTripped
		failures := loop.usage.consecCompactionFailures
		loop.usage.mu.Unlock()
		if tripped || failures != 0 {
			t.Errorf("after a manual compaction: tripped=%v failures=%d, want reset", tripped, failures)
		}
	})
}

// TestContextBreakdownCommand: /context answers with the component
// breakdown, largest tool results named.
func TestContextBreakdownCommand(t *testing.T) {
	loop := New(Options{
		Provider:      &fakeProvider{},
		Model:         "test-model",
		ContextWindow: 200000,
		SystemPrompt:  "base rules",
	})
	loop.messages = []provider.Message{
		sizedMessage(provider.RoleUser, "task"),
		{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockToolUse, ID: "c9", Name: "read_file", Input: map[string]any{"path": "big.go"}}}},
		{Role: provider.RoleTool, Content: []provider.Content{{Type: provider.BlockToolResult, ToolUseID: "c9", Text: strings.Repeat("r", 4000)}}},
	}
	resp, err := loop.Run(context.Background(), "/context")
	if err != nil {
		t.Fatalf("Run /context: %v", err)
	}
	text := resp.Text()
	for _, want := range []string{"context breakdown:", "system:", "tools:", "messages:", "largest tool results:", "read_file", "circuit breaker ok"} {
		if !strings.Contains(text, want) {
			t.Errorf("the breakdown does not carry %q:\n%s", want, text)
		}
	}
}

// TestRestorationBlocks: the state block restores recent files in
// last-change order, live subagents running-first capped, and live
// background jobs running-first capped.
func TestRestorationBlocks(t *testing.T) {
	loop := New(Options{Provider: &fakeProvider{}, WorkDir: t.TempDir()})
	loop.state.recordFile("a.go")
	loop.state.recordFile("b.go")
	loop.state.recordFile("c.go")
	loop.state.recordFile("a.go")
	loop.state.recordFile("d.go")
	loop.state.recordFile("e.go")
	loop.state.recordFile("f.go")
	loop.state.compacted = true

	block := loop.stateBlock()
	recent := block[strings.Index(block, "Most recently changed:"):]
	if !strings.Contains(recent, "- f.go") {
		t.Errorf("the recent section does not lead with the newest file:\n%s", recent)
	}
	if strings.Index(recent, "- f.go") > strings.Index(recent, "- a.go") {
		t.Errorf("recent files are not most-recent-first:\n%s", recent)
	}

	// Subagents from the live registry, running first.
	loop.runner = &SubagentRunner{
		handles: map[string]*agentHandle{
			"h-done": {id: "h-done", agent: "checker", brief: "finished work", state: agentStateDone},
			"h-run":  {id: "h-run", agent: "scout", brief: "running work", state: agentStateWorking},
		},
		order: []string{"h-done", "h-run"},
	}
	sub := loop.subagentsStateBlock()
	if !strings.Contains(sub, "<subagents>") || !strings.Contains(sub, "scout [working] running work (h-run)") {
		t.Errorf("the subagents block = %q, want the running scout", sub)
	}
	if strings.Index(sub, "scout") > strings.Index(sub, "checker") {
		t.Errorf("running subagents are not first:\n%s", sub)
	}

	// Background jobs from the tool seam, running first.
	loop.tools = tools.NewRegistry(&backgroundFake{toolScriptTool{name: "shell"}})
	bg := loop.backgroundStateBlock()
	if !strings.Contains(bg, "<background-work>") || !strings.Contains(bg, "shell_1 [running]") {
		t.Errorf("the background block = %q, want the running job", bg)
	}
	if strings.Index(bg, "shell_1") > strings.Index(bg, "shell_2") {
		t.Errorf("running jobs are not first:\n%s", bg)
	}
}

// TestRenderConversationClipsToolResults: the rendered transcript keeps
// the head and tail of a large tool result and announces the cut.
func TestRenderConversationClipsToolResults(t *testing.T) {
	text := "HEADMARK" + strings.Repeat("m", 5000) + "TAILMARK"
	rendered := renderConversation([]provider.Message{
		{Role: provider.RoleTool, Content: []provider.Content{{Type: provider.BlockToolResult, ToolUseID: "c1", Text: text}}},
	})
	if !strings.Contains(rendered, "HEADMARK") || !strings.Contains(rendered, "TAILMARK") {
		t.Errorf("the clipped render lost an edge:\n%.120q", rendered)
	}
	if !strings.Contains(rendered, "clipped for the summary transcript") {
		t.Errorf("the clip is not announced:\n%.200q", rendered)
	}
	if len(rendered) > summaryClipChars+200 {
		t.Errorf("the rendered result is %d bytes, want bounded near %d", len(rendered), summaryClipChars)
	}
}

// TestRapidRefillBreakerIntegration drives three rapid refill cycles
// through Run without seeding breaker state: first compaction, then two
// rapid ones, and the third rapid trigger trips instead of compacting.
func TestRapidRefillBreakerIntegration(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("answer one"), 600, 10),
		withUsage(finalResponse(headedSummary("SUMMARY ONE")), 100, 20),
		withUsage(finalResponse("answer two"), 720, 10),
		withUsage(finalResponse(headedSummary("SUMMARY TWO")), 100, 20),
		withUsage(finalResponse("answer three"), 830, 10),
		withUsage(finalResponse(headedSummary("SUMMARY THREE")), 100, 20),
		withUsage(finalResponse("answer four"), 940, 10),
		withUsage(finalResponse("answer five"), 200, 10),
	}}
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
	})
	for i := 0; i < 5; i++ {
		if _, err := loop.Run(context.Background(), "the task"); err != nil {
			t.Fatalf("Run %d: %v", i+1, err)
		}
	}
	if got := len(summaryCalls(prov.requests)); got != 3 {
		t.Fatalf("summary calls = %d, want 3 (first + two rapid); the third rapid trigger must trip", got)
	}
	loop.usage.mu.Lock()
	tripped := loop.usage.breakerTripped
	rapid := loop.usage.rapidRefills
	loop.usage.mu.Unlock()
	if !tripped {
		t.Errorf("the breaker did not trip after three rapid refills (rapid=%d)", rapid)
	}
}

// TestFailedSummaryUsageIsAccounted: a compaction that fails after paid
// summary attempts still lands those attempts in the session accounting.
func TestFailedSummaryUsageIsAccounted(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("no headings"), 100, 20),
		withUsage(finalResponse("still none"), 50, 10),
	}}
	loop := New(Options{Provider: prov, Model: "test-model", KeepTail: 1})
	loop.messages = compactConversation()
	if _, _, err := loop.Compact(context.Background()); err == nil {
		t.Fatal("Compact succeeded on two malformed summaries")
	}
	usage := loop.Usage()
	if usage.InputTokens != 150 || usage.OutputTokens != 30 {
		t.Errorf("Usage after the failed compaction = %+v, want the two paid attempts (150 in, 30 out)", usage)
	}
}

// TestApplyShrinkRecordsTheTranscript: a ladder shrink becomes the
// stored conversation and a compaction-shaped transcript event the
// resume rebuild honors.
func TestApplyShrinkRecordsTheTranscript(t *testing.T) {
	recorder := &recordingRecorder{}
	loop := New(Options{Provider: &fakeProvider{}, Recorder: recorder, Model: "test-model"})
	loop.messages = []provider.Message{
		sizedMessage(provider.RoleUser, "oldest task"),
		sizedMessage(provider.RoleAssistant, "oldest answer"),
		sizedMessage(provider.RoleUser, "newest task"),
		sizedMessage(provider.RoleAssistant, "newest answer"),
	}
	loop.applyShrink(loop.messages[2:], 4)

	messages := loop.Messages()
	if len(messages) != 3 {
		t.Fatalf("the stored conversation holds %d messages, want note + kept group", len(messages))
	}
	if !isCompactionSummary(messages[0]) {
		t.Errorf("the head = %q, want the framed shrink note", messages[0].Text())
	}
	if messages[1].Text() != "newest task" || messages[2].Text() != "newest answer" {
		t.Errorf("the kept tail = %q / %q, want the newest group", messages[1].Text(), messages[2].Text())
	}
	found := false
	for _, ev := range recorder.events {
		if ev.Type == session.EventCompaction && ev.Compaction != nil && ev.Compaction.Kept == 2 {
			found = true
		}
	}
	if !found {
		t.Errorf("no compaction event records the shrink: %+v", recorder.events)
	}
}

// TestForkKeepsStringOnlySystemPrompt: a loop configured with the
// SystemPrompt string alone (no blocks) forks with that prompt as the
// first block instead of dropping it.
func TestForkKeepsStringOnlySystemPrompt(t *testing.T) {
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
	}}
	loop := New(Options{
		Provider:     prov,
		Model:        "test-model",
		SystemPrompt: "parent string rules",
		KeepTail:     1,
	})
	loop.messages = compactConversation()
	if _, _, err := loop.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	req := prov.requests[0]
	if len(req.SystemBlocks) != 2 || req.SystemBlocks[0].Text != "parent string rules" {
		t.Errorf("system blocks = %+v, want the parent prompt first, template last", req.SystemBlocks)
	}
}

// TestOverflowClassification pins the error phrases that count as a
// context overflow without matching ordinary failures.
func TestOverflowClassification(t *testing.T) {
	cases := []struct {
		err  string
		want bool
	}{
		{err: "prompt is too long: 213462 tokens > 200000 maximum", want: true},
		{err: "context_length_exceeded", want: true},
		{err: "413 Request Entity Too Large", want: true},
		{err: "the media limit was exceeded", want: true},
		{err: "the model is unreachable", want: false},
		{err: "rate limited, retry later", want: false},
		{err: "", want: false},
	}
	for _, tc := range cases {
		var err error
		if tc.err != "" {
			err = errors.New(tc.err)
		}
		if got := isContextOverflowError(err); got != tc.want {
			t.Errorf("isContextOverflowError(%q) = %v, want %v", tc.err, got, tc.want)
		}
	}

	// A typed status is authoritative: a 429 whose body mentions a token
	// count is a rate limit, not an overflow; a 413 always is.
	rateLimited := &provider.HTTPStatusError{Provider: "x", Status: 429, Body: "413 requests, too many tokens"}
	if isContextOverflowError(rateLimited) {
		t.Errorf("a 429 with overflow-like body text classified as overflow")
	}
	tooLarge := &provider.HTTPStatusError{Provider: "x", Status: 413, Body: "request entity too large"}
	if !isContextOverflowError(tooLarge) {
		t.Errorf("a typed 413 did not classify as overflow")
	}
}

package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/todo"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// stateScriptTool is a tool with a fixed answer, used to drive the tracker
// of the state block without touching the filesystem or a shell.
type stateScriptTool struct {
	name           string
	permissionName string
	output         string
	err            error
}

// Name implements tools.Tool.
func (t *stateScriptTool) Name() string { return t.name }

// PermissionName implements tools.PermissionNamer.
func (t *stateScriptTool) PermissionName() string { return t.permissionName }

// Description implements tools.Tool.
func (t *stateScriptTool) Description() string { return "a scripted test tool" }

// Schema implements tools.Tool.
func (t *stateScriptTool) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements tools.Tool.
func (t *stateScriptTool) Run(context.Context, map[string]any) (string, error) {
	return t.output, t.err
}

// stateBlockOf returns the state block of a request (it rides in the
// trailing per-call block), or "" when it carries none.
func stateBlockOf(req provider.Request) string {
	for _, msg := range req.Messages {
		for _, block := range msg.Content {
			if strings.Contains(block.Text, "<session_state>") {
				return block.Text
			}
		}
	}
	return ""
}

func TestTheStateBlockFollowsCompaction(t *testing.T) {
	todos := todo.NewList()
	todos.Set([]todo.Item{
		{Content: "wire the state block", Status: todo.StatusInProgress, ActiveForm: "wiring the state block"},
		{Content: "run the tests", Status: todo.StatusPending},
	})

	registry := tools.NewRegistry(
		&stateScriptTool{name: "shell", output: "ok\nexit status 0"},
		&stateScriptTool{name: "write_file", output: "wrote a.go (10 bytes)"},
		&stateScriptTool{name: "flaky", err: errors.New("the tool failed\nsecond line")},
	)

	first := withUsage(&provider.Response{
		Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "c1", Name: "shell", Input: map[string]any{"command": "go test ./..."}},
			{Type: provider.BlockToolUse, ID: "c2", Name: "write_file", Input: map[string]any{"path": "a.go", "content": "package a"}},
			{Type: provider.BlockToolUse, ID: "c3", Name: "flaky", Input: map[string]any{}},
		},
		StopReason: "tool_use",
	}, 100, 10)

	prov := &scriptedProvider{responses: []*provider.Response{
		first,
		withUsage(finalResponse("done"), 600, 10),
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("second done"), 200, 10),
		withUsage(finalResponse("third done"), 200, 10),
	}}

	loop := New(Options{
		Provider:            prov,
		Tools:               registry,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
		Todos:               todos,
		WorkDir:             t.TempDir(), // not a repository: no git section
	})

	if _, err := loop.Run(context.Background(), "the first task"); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// The state block is absent before the first compaction.
	if len(prov.requests) < 2 {
		t.Fatalf("the first run made %d requests, want at least 2", len(prov.requests))
	}
	for i := 0; i < 2; i++ {
		if block := stateBlockOf(prov.requests[i]); block != "" {
			t.Errorf("request %d carries a state block before a compaction:\n%s", i, block)
		}
	}

	if _, err := loop.Run(context.Background(), "the second task"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if _, err := loop.Run(context.Background(), "the third task"); err != nil {
		t.Fatalf("third Run: %v", err)
	}

	if got := len(summaryCalls(prov.requests)); got != 1 {
		t.Fatalf("the conversation was compacted %d times, want 1", got)
	}
	if !loop.state.compacted {
		t.Error("a completed compaction did not mark the state tracker as compacted")
	}
	if len(prov.requests) != 5 {
		t.Fatalf("the provider was called %d times, want 5", len(prov.requests))
	}

	// The request after the summary carries the state block.
	block := stateBlockOf(prov.requests[3])
	if block == "" {
		t.Fatal("the request after the compaction carries no state block")
	}
	for _, want := range []string{
		"<session_state>",
		"</session_state>",
		"- [in_progress] wire the state block",
		"- [pending] run the tests",
		"Files changed (1):",
		"- a.go",
		"Last successful checks:",
		"- go test ./...",
		"Unresolved failures:",
		"- flaky: the tool failed",
		"Mode: default",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("the state block does not carry %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "second line") {
		t.Errorf("the state block stores more than one line of a failure:\n%s", block)
	}
	if strings.Contains(block, "Git:") {
		t.Errorf("a directory that is not a repository renders a git section:\n%s", block)
	}

	// The state did not change between the two calls, so the block is
	// byte-identical and the static cache breakpoint before it still hits.
	next := stateBlockOf(prov.requests[4])
	if next != block {
		t.Errorf("the state block changed with unchanged state:\nfirst:\n%s\nsecond:\n%s", block, next)
	}
}

func TestTheStateBlockSitsBetweenDeferredToolsAndSkills(t *testing.T) {
	todos := todo.NewList()
	todos.Set([]todo.Item{{Content: "ship it", Status: todo.StatusInProgress}})

	loop := New(Options{
		Provider:      &fakeProvider{},
		SystemBlocks:  []provider.SystemBlock{{Text: "static rules"}},
		DeferredBlock: func() string { return "deferred catalog" },
		Todos:         todos,
		WorkDir:       t.TempDir(),
	})
	loop.usage.lastCompaction = 1
	loop.state.compacted = true

	// The static rules are the only system block; the state block
	// sits between the deferred catalog and the skill in the
	// trailing per-call block.
	if len(loop.systemBlocks) != 1 || loop.systemBlocks[0].Text != "static rules" {
		t.Fatalf("system blocks = %+v, want the static rules alone", loop.systemBlocks)
	}
	texts := loop.trailingTexts("skill body")
	if len(texts) != 3 {
		t.Fatalf("the trailing block carries %d texts, want 3: %q", len(texts), texts)
	}
	wantPrefix := []string{"\ndeferred catalog", "\n<session_state>", "skill body"}
	for i, want := range wantPrefix {
		if !strings.HasPrefix(texts[i], want) {
			t.Errorf("trailing %d = %q, want it to start with %q", i, texts[i], want)
		}
	}

	// A subagent never receives the state block.
	delegated := New(Options{
		Provider:  &fakeProvider{},
		Todos:     todos,
		WorkDir:   t.TempDir(),
		Delegated: true,
	})
	delegated.usage.lastCompaction = 1
	delegated.state.compacted = true
	for _, text := range delegated.trailingTexts("skill body") {
		if strings.Contains(text, "<session_state>") {
			t.Errorf("a delegated loop carries the state block:\n%s", text)
		}
	}
}

func TestTheStateTrackerIsRebuiltOnRestore(t *testing.T) {
	summary := fmt.Sprintf(compactionFraming, "THE SUMMARY")
	history := []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: summary}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "u1", Name: "write_file", Input: map[string]any{"path": "restored.go"}},
			{Type: provider.BlockToolUse, ID: "u2", Name: "shell", Input: map[string]any{"command": "go build ./..."}},
			{Type: provider.BlockToolUse, ID: "u3", Name: "flaky", Input: map[string]any{}},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "u1", Text: "wrote restored.go (5 bytes)"},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "u2", Text: "ok\nexit status 0"},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "u3", Text: "the tool failed", IsError: true},
		}},
	}

	todos := todo.NewList()
	todos.Set([]todo.Item{{Content: "keep going", Status: todo.StatusInProgress}})

	loop := New(Options{Provider: &fakeProvider{}, Todos: todos, WorkDir: t.TempDir()})
	loop.Restore(History{Messages: history, ContextTokens: 100})

	block := loop.stateBlock()
	if block == "" {
		t.Fatal("a restored compacted conversation carries no state block")
	}
	for _, want := range []string{
		"- [in_progress] keep going",
		"- restored.go",
		"- go build ./...",
		"- flaky: the tool failed",
		"Mode: default",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("the restored state block does not carry %q:\n%s", want, block)
		}
	}

	// Without the compaction summary at the head, the conversation has
	// not been compacted and no state block is rendered.
	plain := New(Options{Provider: &fakeProvider{}, Todos: todos, WorkDir: t.TempDir()})
	plain.Restore(History{Messages: history[1:], ContextTokens: 100})
	if block := plain.stateBlock(); block != "" {
		t.Errorf("an uncompacted restored conversation carries a state block:\n%s", block)
	}
}

func TestTheStateTrackerBoundsAndRedacts(t *testing.T) {
	var state loopState

	for i := 1; i <= 7; i++ {
		state.recordFailure(fmt.Sprintf("tool%d", i), fmt.Sprintf("line one of %d\nline two", i))
	}
	if len(state.openFailures) != stateMaxFailures {
		t.Fatalf("open failures = %d, want %d", len(state.openFailures), stateMaxFailures)
	}
	if state.openFailures[0].tool != "tool3" {
		t.Errorf("the oldest kept failure is %q, want tool3", state.openFailures[0].tool)
	}
	if strings.Contains(state.openFailures[0].summary, "line two") {
		t.Errorf("a failure summary keeps more than one line: %q", state.openFailures[0].summary)
	}

	state.clearFailure("tool4")
	state.recordFailure("tool5", "newer failure")
	if len(state.openFailures) != stateMaxFailures-1 {
		t.Fatalf("open failures after clearing one and replacing one = %d, want %d",
			len(state.openFailures), stateMaxFailures-1)
	}
	for _, failure := range state.openFailures {
		if failure.tool == "tool4" {
			t.Error("a cleared failure is still open")
		}
		if failure.tool == "tool5" && failure.summary != "newer failure" {
			t.Errorf("replaced failure summary = %q, want the newer one", failure.summary)
		}
	}

	for _, command := range []string{"one", "two", "three", "four", "echo ghp_" + strings.Repeat("a", 36)} {
		state.recordCheck(command)
	}
	if len(state.lastChecks) != stateMaxChecks {
		t.Fatalf("checks = %d, want %d", len(state.lastChecks), stateMaxChecks)
	}
	if state.lastChecks[0] != "three" || state.lastChecks[1] != "four" {
		t.Errorf("checks = %v, want the last successful checks", state.lastChecks)
	}
	if strings.Contains(state.lastChecks[2], "ghp_") || !strings.Contains(state.lastChecks[2], "[REDACTED]") {
		t.Errorf("a check keeps a credential: %q", state.lastChecks[2])
	}

	state.recordCheck("three")
	if len(state.lastChecks) != stateMaxChecks || state.lastChecks[stateMaxChecks-1] != "three" {
		t.Errorf("checks after repeating one = %v, want three moved to the end", state.lastChecks)
	}

	state.recordFile("a.go")
	state.recordFile("./sub/../a.go")
	state.recordFile("a.go")
	if len(state.filesChanged) != 1 || state.filesChanged[0] != "a.go" {
		t.Errorf("files changed = %v, want the single normalized path a.go", state.filesChanged)
	}
}

func TestTheStateBlockBindsItsSizeAndRedacts(t *testing.T) {
	loop := New(Options{Provider: &fakeProvider{}, WorkDir: t.TempDir()})
	loop.usage.lastCompaction = 1
	loop.state.compacted = true
	loop.todos = todo.NewList()
	loop.todos.Set([]todo.Item{{
		Content: "use ghp_" + strings.Repeat("a", 36),
		Status:  todo.StatusInProgress,
	}})
	for i := 0; i < stateMaxFiles+5; i++ {
		loop.state.recordFile(fmt.Sprintf("file%02d.go", i))
	}

	block := loop.stateBlock()
	if strings.Contains(block, "ghp_") || !strings.Contains(block, "[REDACTED]") {
		t.Errorf("the state block keeps a credential:\n%s", block)
	}
	if !strings.Contains(block, fmt.Sprintf("Files changed (%d):", stateMaxFiles+5)) {
		t.Errorf("the state block does not carry the total count:\n%s", block)
	}
	if !strings.Contains(block, "… and 5 more") {
		t.Errorf("the state block does not cap the file list:\n%s", block)
	}
	if len(block) > stateMaxBytes {
		t.Errorf("the state block is %d bytes, want at most %d", len(block), stateMaxBytes)
	}
}

func TestTheStateBlockGate(t *testing.T) {
	// The tracker flag is the single source of truth for the gate: it is
	// set by a completed compaction and by restoring a conversation whose
	// head is a compaction summary. The old lastCompaction counter alone
	// does not open the gate.
	cases := []struct {
		name           string
		lastCompaction int
		compacted      bool
		want           bool
	}{
		{name: "neither a live nor a restored compaction", lastCompaction: 0, compacted: false, want: false},
		{name: "last compaction set without the flag", lastCompaction: 1, compacted: false, want: false},
		{name: "flag set without a last compaction", lastCompaction: 0, compacted: true, want: true},
		{name: "flag set with a last compaction", lastCompaction: 1, compacted: true, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := New(Options{Provider: &fakeProvider{}, WorkDir: t.TempDir()})
			loop.usage.lastCompaction = tc.lastCompaction
			loop.state.compacted = tc.compacted
			if got := loop.stateBlock() != ""; got != tc.want {
				t.Errorf("stateBlock present = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTheStateBlockCapsTodosAndTruncates(t *testing.T) {
	t.Run("todo list is capped", func(t *testing.T) {
		todos := todo.NewList()
		items := make([]todo.Item, stateMaxTodos+5)
		for i := range items {
			items[i] = todo.Item{Content: fmt.Sprintf("task %d", i), Status: todo.StatusPending}
		}
		todos.Set(items)

		loop := New(Options{Provider: &fakeProvider{}, Todos: todos, WorkDir: t.TempDir()})
		loop.usage.lastCompaction = 1
		loop.state.compacted = true

		block := loop.stateBlock()
		if !strings.Contains(block, fmt.Sprintf("- … [%d more items]", 5)) {
			t.Errorf("the state block does not cap the todo list:\n%s", block)
		}
		if got := strings.Count(block, "- [pending]"); got != stateMaxTodos {
			t.Errorf("the state block renders %d todo items, want %d", got, stateMaxTodos)
		}
	})

	t.Run("oversized block is truncated at stateMaxBytes", func(t *testing.T) {
		todos := todo.NewList()
		items := make([]todo.Item, stateMaxTodos)
		for i := range items {
			items[i] = todo.Item{Content: strings.Repeat("t", stateMaxEntry), Status: todo.StatusInProgress}
		}
		todos.Set(items)

		loop := New(Options{Provider: &fakeProvider{}, Todos: todos, WorkDir: t.TempDir()})
		loop.usage.lastCompaction = 1
		loop.state.compacted = true
		for i := 0; i < stateMaxFiles; i++ {
			loop.state.recordFile(fmt.Sprintf("file%02d.go", i))
		}
		for i := 0; i < stateMaxChecks; i++ {
			loop.state.recordCheck(fmt.Sprintf("command-%d %s", i, strings.Repeat("c", stateMaxEntry)))
		}
		for i := 0; i < stateMaxFailures; i++ {
			loop.state.recordFailure(fmt.Sprintf("tool%d", i), strings.Repeat("f", stateMaxEntry))
		}

		block := loop.stateBlock()
		if len(block)+1 > stateMaxBytes {
			t.Errorf("the state block plus its separator is %d bytes, want at most %d", len(block)+1, stateMaxBytes)
		}
		if len(block) < stateMaxBytes-1-64 {
			t.Errorf("the state block is %d bytes, want it truncated near %d", len(block), stateMaxBytes)
		}
		if !strings.HasSuffix(block, "</session_state>") {
			tail := block
			if len(tail) > 40 {
				tail = tail[len(tail)-40:]
			}
			t.Errorf("the truncated state block does not end with the closing tag: %q", tail)
		}
		if !strings.Contains(block, "…") {
			t.Errorf("the truncated state block does not announce the cut:\n%s", block)
		}
	})
}

func TestResetAndRestoreClearCompactionState(t *testing.T) {
	pre := []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "the old task"}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockText, Text: "the old answer"}}},
	}

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY")), 100, 20),
		withUsage(finalResponse("done"), 100, 10),
	}}
	loop := New(Options{
		Provider:            prov,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
		WorkDir:             t.TempDir(),
	})
	loop.Restore(History{Messages: pre, ContextTokens: 600})
	if _, err := loop.Run(context.Background(), "compact me"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !loop.state.compacted {
		t.Fatal("the conversation was not marked compacted")
	}
	if loop.stateBlock() == "" {
		t.Fatal("the compacted conversation renders no state block")
	}

	loop.Reset()
	if block := loop.stateBlock(); block != "" {
		t.Errorf("Reset left the state block active:\n%s", block)
	}
	if got := loop.ContextTokens(); got != 0 {
		t.Errorf("ContextTokens after Reset = %d, want 0", got)
	}
	if loop.usage.lastCompaction != 0 {
		t.Errorf("lastCompaction after Reset = %d, want 0", loop.usage.lastCompaction)
	}
	if loop.state.gitReady || loop.state.gitText != "" {
		t.Error("Reset left the cached git status behind")
	}

	prov2 := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse(headedSummary("THE SUMMARY AGAIN")), 100, 20),
		withUsage(finalResponse("done again"), 100, 10),
	}}
	loop.provider = prov2
	loop.Restore(History{Messages: pre, ContextTokens: 600})
	if block := loop.stateBlock(); block != "" {
		t.Errorf("restoring pre-compaction messages left a state block:\n%s", block)
	}
	if loop.usage.lastCompaction != 0 {
		t.Errorf("restoring pre-compaction messages kept lastCompaction = %d, want 0", loop.usage.lastCompaction)
	}
	if _, err := loop.Run(context.Background(), "next task"); err != nil {
		t.Fatalf("third Run: %v", err)
	}
	if got := len(summaryCalls(prov2.requests)); got != 1 {
		t.Fatalf("compaction after reset and restore ran %d times, want 1 (not suppressed)", got)
	}
	if strings.Contains(prov2.requests[0].SystemText(), "<session_state>") {
		t.Error("the summary request of a freshly restored conversation carries a state block")
	}

	// A restored pre-compaction conversation below the threshold makes a
	// normal request with no state block.
	prov3 := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("plain answer"), 100, 10),
	}}
	plain := New(Options{
		Provider:            prov3,
		Permission:          allowAll{},
		Model:               "test-model",
		ContextWindow:       1000,
		CompactionThreshold: 0.5,
		KeepTail:            1,
		WorkDir:             t.TempDir(),
	})
	plain.Restore(History{Messages: pre, ContextTokens: 400})
	if _, err := plain.Run(context.Background(), "another task"); err != nil {
		t.Fatalf("Run on the plain restored loop: %v", err)
	}
	if strings.Contains(prov3.requests[0].SystemText(), "<session_state>") {
		t.Error("a restored uncompacted conversation carries a state block")
	}
	if got := len(summaryCalls(prov3.requests)); got != 0 {
		t.Errorf("a restored conversation below the threshold compacted %d times, want 0", got)
	}
}

func TestSystemPromptOnlyLoopKeepsBasePromptWithStateBlock(t *testing.T) {
	todos := todo.NewList()
	todos.Set([]todo.Item{{Content: "ship the prompt", Status: todo.StatusInProgress}})

	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(finalResponse("done"), 100, 10),
	}}
	loop := New(Options{
		Provider:     prov,
		Permission:   allowAll{},
		SystemPrompt: "BASE SYSTEM RULES",
		Todos:        todos,
		WorkDir:      t.TempDir(),
	})
	loop.state.compacted = true

	if _, err := loop.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	req := prov.requests[0]
	if len(req.SystemBlocks) == 0 {
		t.Fatal("the normal turn carries no system blocks")
	}
	text := req.SystemText()
	if !strings.HasPrefix(text, "BASE SYSTEM RULES") {
		t.Errorf("the base system prompt is not the first block:\n%s", text)
	}
	state := stateBlockOf(req)
	for _, want := range []string{"<session_state>", "ship the prompt"} {
		if !strings.Contains(state, want) {
			t.Errorf("the trailing state block does not carry %q:\n%s", want, state)
		}
	}
}

func TestTheStateTrackerUsesWireToolNamesAcrossRestore(t *testing.T) {
	registry := tools.NewRegistry(&stateScriptTool{
		name:           "srv__tool",
		permissionName: "srv/tool",
		err:            errors.New("boom"),
	})
	prov := &scriptedProvider{responses: []*provider.Response{
		withUsage(toolUseResponse("c1", "srv__tool", map[string]any{}), 100, 10),
		withUsage(finalResponse("done"), 100, 10),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: allowAll{},
		WorkDir:    t.TempDir(),
	})
	if _, err := loop.Run(context.Background(), "use the server tool"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(loop.state.openFailures) != 1 {
		t.Fatalf("live open failures = %+v, want 1", loop.state.openFailures)
	}
	if got := loop.state.openFailures[0].tool; got != "srv__tool" {
		t.Fatalf("live failure keyed by %q, want the wire tool name srv__tool", got)
	}

	history := append([]provider.Message(nil), loop.Messages()...)
	history = append(history,
		provider.Message{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "c2", Name: "srv__tool", Input: map[string]any{}},
		}},
		provider.Message{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "c2", Text: "ok"},
		}},
	)
	restored := New(Options{
		Provider:   &fakeProvider{},
		Tools:      registry,
		Permission: allowAll{},
		WorkDir:    t.TempDir(),
	})
	restored.Restore(History{Messages: history, ContextTokens: 100})
	if len(restored.state.openFailures) != 0 {
		t.Errorf("restored open failures = %+v, want the later success to clear the wire-name failure",
			restored.state.openFailures)
	}
}

func TestIsCompactionSummaryRequiresTheFullFraming(t *testing.T) {
	full := fmt.Sprintf(compactionFraming, "THE SUMMARY")
	if !isCompactionSummary(provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: full}},
	}) {
		t.Fatal("the framed summary is not recognized as a compaction summary")
	}

	cases := []struct {
		name string
		text string
	}{
		{name: "tag only", text: "<conversation_summary>\nnot a real summary"},
		{name: "tags without the framing sentence", text: "<conversation_summary>\nnot a real summary\n</conversation_summary>"},
		{name: "missing closing tag", text: "<conversation_summary>\n" + compactionSummaryLead + "\nTHE SUMMARY"},
		{name: "missing opening tag", text: compactionSummaryLead + "\nTHE SUMMARY\n</conversation_summary>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if isCompactionSummary(provider.Message{
				Role:    provider.RoleUser,
				Content: []provider.Content{{Type: provider.BlockText, Text: tc.text}},
			}) {
				t.Errorf("%q was taken for a compaction summary", tc.text)
			}
		})
	}

	// A first user message that only starts with the opening tag is not a
	// compaction: no state block, and message 0 is still walked for an
	// in-flight edit.
	pre := []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Content{
			{Type: provider.BlockText, Text: "<conversation_summary>\nnot a real summary"},
			{Type: provider.BlockToolUse, ID: "w1", Name: "write_file", Input: map[string]any{"path": "a.go"}},
		}},
		{Role: provider.RoleTool, Content: []provider.Content{
			{Type: provider.BlockToolResult, ToolUseID: "w1", Text: "wrote a.go"},
		}},
	}

	loop := New(Options{Provider: &fakeProvider{}, WorkDir: t.TempDir()})
	loop.Restore(History{Messages: pre, ContextTokens: 100})
	if block := loop.stateBlock(); block != "" {
		t.Errorf("a tag-only first message turned on the state block:\n%s", block)
	}
	if keep := inFlightPaths(pre, ""); !keep[normalizePrunePath("a.go")] {
		t.Error("inFlightPaths skipped message 0 after a tag-only first message")
	}
}

func TestTheStateTrackerRecordsShellFailureWithCommand(t *testing.T) {
	loop := New(Options{Provider: &fakeProvider{}})
	call := provider.Content{
		Type:  provider.BlockToolUse,
		ID:    "c1",
		Name:  "shell",
		Input: map[string]any{"command": "go test ./... " + fakeGHPToken},
	}
	loop.trackToolOutcome(call, "boom\nexit status 2", false)
	if len(loop.state.openFailures) != 1 {
		t.Fatalf("open failures = %+v, want 1", loop.state.openFailures)
	}
	failure := loop.state.openFailures[0]
	if failure.tool != "shell" {
		t.Errorf("failure tool = %q, want shell", failure.tool)
	}
	for _, want := range []string{"exit status 2", "go test ./...", "[REDACTED]"} {
		if !strings.Contains(failure.summary, want) {
			t.Errorf("shell failure summary %q does not carry %q", failure.summary, want)
		}
	}
	if strings.Contains(failure.summary, "ghp_") {
		t.Errorf("shell failure summary keeps the credential: %q", failure.summary)
	}
}

func TestTheCompactionGrowthBaseline(t *testing.T) {
	t.Run("restored compacted conversation with no measurement", func(t *testing.T) {
		summary := fmt.Sprintf(compactionFraming, "THE SUMMARY")
		restored := []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: summary}}},
		}
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse("first answer"), 600, 10),
			withUsage(finalResponse("second answer"), 700, 10),
			withUsage(finalResponse(headedSummary("THE SECOND SUMMARY")), 100, 20),
			withUsage(finalResponse("third answer"), 200, 10),
		}}
		loop := New(Options{
			Provider:            prov,
			Permission:          allowAll{},
			Model:               "test-model",
			ContextWindow:       1000,
			CompactionThreshold: 0.5,
			KeepTail:            1,
		})
		loop.Restore(History{Messages: restored, ContextTokens: 0})
		if loop.usage.lastCompaction != -1 {
			t.Fatalf("restored baseline = %d, want -1 for an unknown baseline", loop.usage.lastCompaction)
		}

		if _, err := loop.Run(context.Background(), "first task"); err != nil {
			t.Fatalf("first Run: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 0 {
			t.Fatalf("the restored conversation compacted before any measurement: %d summaries", got)
		}

		if _, err := loop.Run(context.Background(), "second task"); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 0 {
			t.Fatalf("the first measured call re-compacted the restored summary: %d summaries", got)
		}
		// The baseline is the effective size now — the 600 measured
		// tokens plus the estimated answer and prompt appended since.
		if loop.usage.lastCompaction < 600 || loop.usage.lastCompaction >= 700 {
			t.Errorf("baseline after the first measured call = %d, want the effective size in [600,700)", loop.usage.lastCompaction)
		}

		// contextTokens is now 700: 700 >= 600 + minGrowth (100), so the
		// next run compacts.
		if _, err := loop.Run(context.Background(), "third task"); err != nil {
			t.Fatalf("third Run: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 1 {
			t.Fatalf("after the context grew past the baseline, compaction ran %d times, want 1", got)
		}
	})

	t.Run("manual compaction before any measurement", func(t *testing.T) {
		prov := &scriptedProvider{responses: []*provider.Response{
			withUsage(finalResponse(headedSummary("THE MANUAL SUMMARY")), 100, 20),
			withUsage(finalResponse("first answer"), 600, 10),
			withUsage(finalResponse("second answer"), 700, 10),
			withUsage(finalResponse(headedSummary("THE AUTO SUMMARY")), 100, 20),
			withUsage(finalResponse("third answer"), 200, 10),
		}}
		loop := New(Options{
			Provider:            prov,
			Permission:          allowAll{},
			Model:               "test-model",
			ContextWindow:       1000,
			CompactionThreshold: 0.5,
			KeepTail:            1,
		})
		pre := []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "old task"}}},
			{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockText, Text: "old answer"}}},
		}
		loop.Restore(History{Messages: pre, ContextTokens: 0})

		if _, _, err := loop.Compact(context.Background()); err != nil {
			t.Fatalf("Compact: %v", err)
		}
		if loop.usage.lastCompaction != -1 {
			t.Fatalf("manual compaction baseline = %d, want -1 for an unknown baseline", loop.usage.lastCompaction)
		}
		if got := len(summaryCalls(prov.requests)); got != 1 {
			t.Fatalf("manual compaction made %d summary calls, want 1", got)
		}

		// The run before any measurement does not compact; its response
		// measures 600.
		if _, err := loop.Run(context.Background(), "next task"); err != nil {
			t.Fatalf("Run after Compact: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 1 {
			t.Fatalf("an unmeasured run compacted: %d summaries, want 1", got)
		}

		// The first measured run establishes the baseline and does not
		// immediately recompact; its response measures 700.
		if _, err := loop.Run(context.Background(), "another task"); err != nil {
			t.Fatalf("first measured Run: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 1 {
			t.Fatalf("the first measured run after manual compaction re-compacted: %d summaries, want 1", got)
		}
		// The baseline is the effective size now — the 600 measured
		// tokens plus the estimated answer and prompt appended since.
		if loop.usage.lastCompaction < 600 || loop.usage.lastCompaction >= 700 {
			t.Errorf("baseline after the first measured call = %d, want the effective size in [600,700)", loop.usage.lastCompaction)
		}

		// The context grew past the baseline, so the next run compacts.
		if _, err := loop.Run(context.Background(), "third task"); err != nil {
			t.Fatalf("third Run: %v", err)
		}
		if got := len(summaryCalls(prov.requests)); got != 2 {
			t.Fatalf("compaction after growth ran %d times, want 2 (manual plus auto)", got)
		}
	})
}

func TestTheStateBlockCapsToolNames(t *testing.T) {
	loop := New(Options{Provider: &fakeProvider{}, WorkDir: t.TempDir()})
	loop.state.compacted = true
	loop.state.recordFailure(strings.Repeat("t", 200), "boom")

	block := loop.stateBlock()
	var line string
	for _, candidate := range strings.Split(block, "\n") {
		if strings.HasPrefix(candidate, "- ") {
			line = candidate
			break
		}
	}
	if line == "" {
		t.Fatalf("the state block carries no failure line:\n%s", block)
	}
	if strings.Contains(line, strings.Repeat("t", toolNameMaxBytes+1)) {
		t.Errorf("the failure tool name is not capped: %q", line)
	}
	if !strings.Contains(line, "…") {
		t.Errorf("the capped failure tool name does not announce the cut: %q", line)
	}
}

func TestTheStateBlockGitStatus(t *testing.T) {
	t.Run("a directory that is not a repository has an empty block", func(t *testing.T) {
		dir := t.TempDir()
		if exec.Command("git", "-C", dir, "rev-parse", "--is-inside-work-tree").Run() == nil {
			t.Skipf("%s lies inside a git repository; the non-repository case cannot be asserted here", dir)
		}
		loop := New(Options{Provider: &fakeProvider{}, WorkDir: dir})
		if got := loop.gitStatusBlock(); got != "" {
			t.Errorf("git status of a non-repository directory = %q, want empty", got)
		}
	})

	t.Run("without a working directory the block is empty", func(t *testing.T) {
		loop := New(Options{Provider: &fakeProvider{}})
		if got := loop.gitStatusBlock(); got != "" {
			t.Errorf("git status without a working directory = %q, want empty", got)
		}
	})

	t.Run("cached git status renders and reset clears the cache", func(t *testing.T) {
		loop := New(Options{Provider: &fakeProvider{}, WorkDir: t.TempDir()})
		loop.usage.lastCompaction = 1
		loop.state.compacted = true
		loop.state.gitReady = true
		loop.state.gitText = "branch: main\n M a.go"

		block := loop.stateBlock()
		want := "Mode: default\nGit:\nbranch: main\n M a.go\n</session_state>"
		if !strings.Contains(block, want) {
			t.Errorf("the state block does not render the cached git status:\n%s", block)
		}

		loop.resetGitCache()
		if got := loop.gitStatusBlock(); got != "" {
			t.Errorf("git status after the cache reset = %q, want empty", got)
		}
	})
}

package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// probeTool is a test tool with a configurable deferred flag, display name,
// schema and behavior.
type probeTool struct {
	name     string
	display  string
	deferred bool
	schema   map[string]any

	mu    sync.Mutex
	calls int
	last  map[string]any

	onRun func(ctx context.Context, args map[string]any) (string, error)
}

// Name implements tools.Tool.
func (t *probeTool) Name() string { return t.name }

// Description implements tools.Tool.
func (t *probeTool) Description() string { return "a probe tool" }

// Schema implements tools.Tool.
func (t *probeTool) Schema() map[string]any {
	if t.schema != nil {
		return t.schema
	}
	return map[string]any{"type": "object"}
}

// Run implements tools.Tool.
func (t *probeTool) Run(ctx context.Context, args map[string]any) (string, error) {
	t.mu.Lock()
	t.calls++
	t.last = args
	t.mu.Unlock()
	if t.onRun != nil {
		return t.onRun(ctx, args)
	}
	return "ran " + t.name, nil
}

// Deferred implements tools.Deferred.
func (t *probeTool) Deferred() bool { return t.deferred }

// DisplayName implements tools.DisplayNamer.
func (t *probeTool) DisplayName() string {
	if t.display != "" {
		return t.display
	}
	return t.name
}

func (t *probeTool) callCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

// safeProbeTool marks a probeTool as concurrency-safe.
type safeProbeTool struct {
	*probeTool
}

// ConcurrencySafe implements tools.ConcurrencySafe.
func (*safeProbeTool) ConcurrencySafe(map[string]any) bool { return true }

// countingPermission is a permission manager that counts its decisions.
type countingPermission struct {
	decision permission.Decision

	mu    sync.Mutex
	calls int
	names []string
}

func (m *countingPermission) Decide(_ context.Context, call permission.ToolCall) (permission.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.names = append(m.names, call.Name)
	return m.decision, nil
}

func (m *countingPermission) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

func (m *countingPermission) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// decidingPermission delegates the permission decision to a function.
type decidingPermission func(ctx context.Context, call permission.ToolCall) (permission.Decision, error)

var _ permission.Manager = decidingPermission(nil)

func (f decidingPermission) Decide(ctx context.Context, call permission.ToolCall) (permission.Decision, error) {
	return f(ctx, call)
}

func (decidingPermission) Remember(context.Context, permission.ToolCall, bool, permission.Scope) error {
	return nil
}

// failingToolCallRecorder records every event except the tool_call of failID,
// which fails, and stops recording afterwards to simulate a full disk.
type failingToolCallRecorder struct {
	mu     sync.Mutex
	events []session.Event
	failID string
}

func (r *failingToolCallRecorder) Record(ev session.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ev.Type == session.EventToolCall && ev.Tool != nil && ev.Tool.ID == r.failID {
		return errors.New("the disk is full")
	}
	r.events = append(r.events, ev)
	return nil
}

func toolDefinitionNames(defs []provider.ToolDefinition) string {
	names := make([]string, len(defs))
	for i, def := range defs {
		names[i] = def.Name
	}
	return strings.Join(names, ",")
}

func TestToolDefinitionsSkipsDeferredUntilLoaded(t *testing.T) {
	t.Run("deferred tool is offered only after MarkLoaded", func(t *testing.T) {
		deferred := &probeTool{name: "srv_tool", display: "srv/tool", deferred: true}
		eager := &fakeTool{name: "eager_tool"}
		hidden := &fakeTool{name: "hidden_tool"}
		loop := New(Options{
			Tools:       tools.NewRegistry(deferred, eager, hidden),
			HiddenTools: []string{"hidden_tool"},
		})

		if got := toolDefinitionNames(loop.toolDefinitions(false)); got != "eager_tool" {
			t.Errorf("definitions before load = %q, want only the eager tool", got)
		}

		loop.MarkLoaded([]string{"srv_tool"})
		if got := toolDefinitionNames(loop.toolDefinitions(false)); got != "srv_tool,eager_tool" {
			t.Errorf("definitions after load = %q, want the deferred tool then the eager tool", got)
		}
		if loop.IsLoaded("srv_tool") != true {
			t.Error("IsLoaded reports false after MarkLoaded")
		}
	})

	t.Run("loaded name is pruned when the tool leaves the registry", func(t *testing.T) {
		registry := tools.NewRegistry(&probeTool{name: "srv_tool", display: "srv/tool", deferred: true})
		loop := New(Options{Tools: registry})
		loop.MarkLoaded([]string{"srv_tool"})

		registry.Replace([]string{"srv_tool"}, nil)

		if got := toolDefinitionNames(loop.toolDefinitions(false)); got != "" {
			t.Errorf("definitions after removal = %q, want none", got)
		}
		if loop.IsLoaded("srv_tool") {
			t.Error("the loaded name of a removed tool was not pruned")
		}
	})

	t.Run("a Loop literal without a loaded set skips deferred tools", func(t *testing.T) {
		loop := &Loop{tools: tools.NewRegistry(&probeTool{
			name: "srv_tool", display: "srv/tool", deferred: true,
		})}
		if got := toolDefinitionNames(loop.toolDefinitions(false)); got != "" {
			t.Errorf("definitions with a nil loaded set = %q, want none", got)
		}
		if loop.IsLoaded("srv_tool") {
			t.Error("IsLoaded reports true on a nil loaded set")
		}
		loop.MarkLoaded([]string{"srv_tool"})
		if loop.IsLoaded("srv_tool") {
			t.Error("MarkLoaded recorded a name on a nil loaded set")
		}
	})
}

func TestLoadedSetNilSafety(t *testing.T) {
	var s *loadedSet
	if s.has("x") {
		t.Error("has on a nil receiver reports true")
	}
	s.markLoaded([]string{"x"})
	s.prune(map[string]bool{})
	if s.has("x") {
		t.Error("has on a nil receiver reports true after markLoaded")
	}

	empty := &loadedSet{}
	if empty.has("x") {
		t.Error("has on a nil map reports true")
	}
	empty.markLoaded([]string{"x"})
	empty.prune(map[string]bool{})
	if empty.has("x") {
		t.Error("markLoaded recorded a name on a nil map")
	}
}

func TestRunToolsDeferredToolGate(t *testing.T) {
	cases := []struct {
		name   string
		loaded bool
	}{
		{name: "unloaded deferred tool is refused without permission or run"},
		{name: "loaded deferred tool runs", loaded: true},
	}

	const wantRefusal = `srv_tool: tool exists but is not loaded: call search_tools with "srv/tool" to load its schema first`

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := &probeTool{name: "srv_tool", display: "srv/tool", deferred: true}
			perm := &countingPermission{decision: permission.Allow}
			loop := New(Options{
				Tools:      tools.NewRegistry(tool),
				Permission: perm,
			})
			if tc.loaded {
				loop.MarkLoaded([]string{"srv_tool"})
			}

			calls := []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    "call-1",
				Name:  "srv_tool",
				Input: map[string]any{},
			}}
			msgs, err := loop.runTools(context.Background(), calls)
			if err != nil {
				t.Fatalf("runTools: %v", err)
			}
			if len(msgs) != 1 {
				t.Fatalf("results = %d, want 1", len(msgs))
			}
			block := msgs[0].Content[0]

			if !tc.loaded {
				if !block.IsError {
					t.Error("the unloaded deferred call was not an error")
				}
				if block.Text != wantRefusal {
					t.Errorf("result = %q, want %q", block.Text, wantRefusal)
				}
				if !strings.Contains(block.Text, "exists but is not loaded") || !strings.Contains(block.Text, "search_tools") {
					t.Errorf("result = %q, want the not-loaded hint", block.Text)
				}
				if tool.callCount() != 0 {
					t.Errorf("the deferred tool ran %d times, want 0", tool.callCount())
				}
				if perm.count() != 0 {
					t.Errorf("the permission manager was asked %d times, want 0", perm.count())
				}
				return
			}

			if block.IsError {
				t.Errorf("the loaded deferred call failed: %q", block.Text)
			}
			if block.Text != "ran srv_tool" {
				t.Errorf("result = %q, want %q", block.Text, "ran srv_tool")
			}
			if tool.callCount() != 1 {
				t.Errorf("the loaded deferred tool ran %d times, want 1", tool.callCount())
			}
			if perm.count() != 1 {
				t.Errorf("the permission manager was asked %d times, want 1", perm.count())
			}
		})
	}
}

func TestRunToolRefusesUnloadedDeferredTool(t *testing.T) {
	tool := &probeTool{name: "srv_tool", display: "srv/tool", deferred: true}
	loop := New(Options{Tools: tools.NewRegistry(tool)})
	call := provider.Content{Type: provider.BlockToolUse, ID: "call-1", Name: "srv_tool", Input: map[string]any{}}

	_, err := loop.runTool(context.Background(), call)
	if err == nil {
		t.Fatal("runTool ran an unloaded deferred tool")
	}
	const want = `srv_tool: tool exists but is not loaded: call search_tools with "srv/tool" to load its schema first`
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if tool.callCount() != 0 {
		t.Errorf("the tool ran %d times, want 0", tool.callCount())
	}

	loop.MarkLoaded([]string{"srv_tool"})
	out, err := loop.runTool(context.Background(), call)
	if err != nil {
		t.Fatalf("runTool after MarkLoaded: %v", err)
	}
	if out != "ran srv_tool" {
		t.Errorf("output = %q, want %q", out, "ran srv_tool")
	}
	if tool.callCount() != 1 {
		t.Errorf("the tool ran %d times, want 1", tool.callCount())
	}
}

func TestRunToolsValidatesArguments(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{"type": "string"},
		},
		"required": []string{"path"},
	}
	cases := []struct {
		name          string
		input         map[string]any
		wantText      string
		wantIsError   bool
		wantCalls     int
		wantDecisions int
	}{
		{
			name:          "missing required argument",
			input:         map[string]any{},
			wantText:      `read_file: missing required argument "path"`,
			wantIsError:   true,
			wantCalls:     0,
			wantDecisions: 0,
		},
		{
			name:          "valid arguments run",
			input:         map[string]any{"path": "a.go"},
			wantText:      "ran read_file",
			wantIsError:   false,
			wantCalls:     1,
			wantDecisions: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := &probeTool{name: "read_file", schema: schema}
			perm := &countingPermission{decision: permission.Allow}
			loop := New(Options{
				Tools:      tools.NewRegistry(tool),
				Permission: perm,
			})
			calls := []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    "call-1",
				Name:  "read_file",
				Input: tc.input,
			}}

			msgs, err := loop.runTools(context.Background(), calls)
			if err != nil {
				t.Fatalf("runTools: %v", err)
			}
			if len(msgs) != 1 {
				t.Fatalf("results = %d, want 1", len(msgs))
			}
			block := msgs[0].Content[0]
			if block.IsError != tc.wantIsError {
				t.Errorf("IsError = %v, want %v", block.IsError, tc.wantIsError)
			}
			if block.Text != tc.wantText {
				t.Errorf("result = %q, want %q", block.Text, tc.wantText)
			}
			if tool.callCount() != tc.wantCalls {
				t.Errorf("the tool ran %d times, want %d", tool.callCount(), tc.wantCalls)
			}
			if perm.count() != tc.wantDecisions {
				t.Errorf("the permission manager was asked %d times, want %d", perm.count(), tc.wantDecisions)
			}
		})
	}
}

func TestGatedCallsSkipPreToolUseAndFirePostToolUseFailure(t *testing.T) {
	validationSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{"type": "string"},
		},
		"required": []string{"path"},
	}
	cases := []struct {
		name string
		tool *probeTool
		call provider.Content
	}{
		{
			name: "unloaded deferred tool",
			tool: &probeTool{name: "srv_tool", display: "srv/tool", deferred: true},
			call: provider.Content{
				Type: provider.BlockToolUse, ID: "call-1", Name: "srv_tool", Input: map[string]any{},
			},
		},
		{
			name: "validation failure",
			tool: &probeTool{name: "read_file", schema: validationSchema},
			call: provider.Content{
				Type: provider.BlockToolUse, ID: "call-1", Name: "read_file", Input: map[string]any{},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "hooks.log")
			perm := &countingPermission{decision: permission.Allow}
			loop := New(Options{
				Tools:      tools.NewRegistry(tc.tool),
				Permission: perm,
				Hooks: hooks.NewExecutor([]hooks.Hook{
					{
						Event:   hooks.EventPreToolUse,
						Matcher: tc.tool.name,
						Command: markerCommand("pre", marker),
						Source:  hooks.SourceUser,
					},
					{
						Event:   hooks.EventPostToolUseFailure,
						Matcher: tc.tool.name,
						Command: markerCommand("post", marker),
						Source:  hooks.SourceUser,
					},
				}, nil),
			})

			msgs, err := loop.runTools(context.Background(), []provider.Content{tc.call})
			if err != nil {
				t.Fatalf("runTools: %v", err)
			}
			if len(msgs) != 1 || !msgs[0].Content[0].IsError {
				t.Fatalf("results = %+v, want one error result", msgs)
			}

			lines := readMarkerLines(t, marker)
			if len(lines) != 1 || lines[0] != "post" {
				t.Errorf("hook markers = %v, want only the PostToolUseFailure hook", lines)
			}
			if tc.tool.callCount() != 0 {
				t.Errorf("the tool ran %d times, want 0", tc.tool.callCount())
			}
			if perm.count() != 0 {
				t.Errorf("the permission manager was asked %d times, want 0", perm.count())
			}
		})
	}
}

func TestRunToolsRefusesUnknownToolsAtTheGate(t *testing.T) {
	perm := &countingPermission{decision: permission.Allow}
	loop := New(Options{
		Tools:      tools.NewRegistry(&probeTool{name: "known"}),
		Permission: perm,
	})
	calls := []provider.Content{{
		Type:  provider.BlockToolUse,
		ID:    "call-1",
		Name:  "missing",
		Input: map[string]any{},
	}}

	msgs, err := loop.runTools(context.Background(), calls)
	if err != nil {
		t.Fatalf("runTools: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("results = %d, want 1", len(msgs))
	}
	block := msgs[0].Content[0]
	if !block.IsError {
		t.Error("the unknown tool call was not an error")
	}
	if !strings.Contains(block.Text, "unknown tool: missing") {
		t.Errorf("result = %q, want it to say unknown tool: missing", block.Text)
	}
	if perm.count() != 0 {
		t.Errorf("the permission manager was asked %d times, want 0", perm.count())
	}
}

func TestRunToolsFlushesQueuedResultsOnGateError(t *testing.T) {
	t.Run("a decide error flushes the approved call already queued", func(t *testing.T) {
		base := &probeTool{name: "probe"}
		safe := &safeProbeTool{probeTool: base}
		recorder := &eventRecorder{}
		decides := 0
		perm := decidingPermission(func(context.Context, permission.ToolCall) (permission.Decision, error) {
			decides++
			if decides == 2 {
				return permission.Allow, errors.New("the policy cannot be read")
			}
			return permission.Allow, nil
		})
		loop := New(Options{
			Tools:      tools.NewRegistry(safe),
			Permission: perm,
			Recorder:   recorder,
		})
		calls := []provider.Content{
			{Type: provider.BlockToolUse, ID: "call-1", Name: "probe", Input: map[string]any{}},
			{Type: provider.BlockToolUse, ID: "call-2", Name: "probe", Input: map[string]any{}},
		}

		if _, err := loop.runTools(context.Background(), calls); err == nil {
			t.Fatal("runTools returned no error, want the decision failure")
		}
		if base.callCount() != 0 {
			t.Errorf("the tool ran %d times, want 0", base.callCount())
		}

		recorder.mu.Lock()
		events := append([]session.Event(nil), recorder.events...)
		recorder.mu.Unlock()
		var results []session.ToolInfo
		for _, ev := range events {
			if ev.Type == session.EventToolResult && ev.Tool != nil {
				results = append(results, *ev.Tool)
			}
		}
		if len(results) != 1 {
			t.Fatalf("recorded tool results = %d, want 1 for the queued call", len(results))
		}
		if results[0].ID != "call-1" || !results[0].IsError || !strings.Contains(results[0].Output, "the policy cannot be read") {
			t.Errorf("flushed result = %+v, want the gate error on call-1", results[0])
		}
	})

	t.Run("a record error flushes the immediate call already queued", func(t *testing.T) {
		schema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"n": map[string]any{"type": "string"},
			},
			"required": []string{"n"},
		}
		base := &probeTool{name: "probe", schema: schema}
		safe := &safeProbeTool{probeTool: base}
		recorder := &failingToolCallRecorder{failID: "call-2"}
		marker := filepath.Join(t.TempDir(), "hooks.log")
		loop := New(Options{
			Tools:      tools.NewRegistry(safe),
			Permission: &countingPermission{decision: permission.Allow},
			Recorder:   recorder,
			Hooks: hooks.NewExecutor([]hooks.Hook{{
				Event:   hooks.EventPostToolUseFailure,
				Matcher: "probe",
				Command: markerCommand("post", marker),
				Source:  hooks.SourceUser,
			}}, nil),
		})
		calls := []provider.Content{
			{Type: provider.BlockToolUse, ID: "call-1", Name: "probe", Input: map[string]any{}},
			{Type: provider.BlockToolUse, ID: "call-2", Name: "probe", Input: map[string]any{"n": "ok"}},
		}

		if _, err := loop.runTools(context.Background(), calls); err == nil {
			t.Fatal("runTools returned no error, want the record failure")
		}
		if base.callCount() != 0 {
			t.Errorf("the tool ran %d times, want 0", base.callCount())
		}

		recorder.mu.Lock()
		events := append([]session.Event(nil), recorder.events...)
		recorder.mu.Unlock()
		var results []session.ToolInfo
		for _, ev := range events {
			if ev.Type == session.EventToolResult && ev.Tool != nil {
				results = append(results, *ev.Tool)
			}
		}
		if len(results) != 1 {
			t.Fatalf("recorded tool results = %d, want 1 for the queued call", len(results))
		}
		if results[0].ID != "call-1" || !results[0].IsError || !strings.Contains(results[0].Output, "missing required argument") {
			t.Errorf("flushed result = %+v, want the validation refusal of call-1", results[0])
		}

		lines := readMarkerLines(t, marker)
		if len(lines) != 1 || lines[0] != "post" {
			t.Errorf("hook markers = %v, want the PostToolUseFailure of the immediate refusal", lines)
		}
	})
}

func TestRunToolsRunsSafeCallsConcurrently(t *testing.T) {
	entered := make(chan string, 3)
	release := make(chan struct{})
	var inFlight atomic.Int32

	base := &probeTool{name: "probe"}
	base.onRun = func(_ context.Context, args map[string]any) (string, error) {
		inFlight.Add(1)
		defer inFlight.Add(-1)
		id := fmt.Sprint(args["n"])
		entered <- id
		<-release
		return "out-" + id, nil
	}
	safe := &safeProbeTool{probeTool: base}
	loop := New(Options{
		Tools:      tools.NewRegistry(safe),
		Permission: &countingPermission{decision: permission.Allow},
	})

	calls := make([]provider.Content, 3)
	for i := range calls {
		calls[i] = provider.Content{
			Type:  provider.BlockToolUse,
			ID:    fmt.Sprintf("call-%d", i),
			Name:  "probe",
			Input: map[string]any{"n": fmt.Sprint(i)},
		}
	}

	type runResult struct {
		msgs []provider.Message
		err  error
	}
	done := make(chan runResult, 1)
	go func() {
		msgs, err := loop.runTools(context.Background(), calls)
		done <- runResult{msgs: msgs, err: err}
	}()

	seen := make(map[string]bool, len(calls))
	timeout := time.After(2 * time.Second)
	for len(seen) < len(calls) {
		select {
		case id := <-entered:
			seen[id] = true
		case <-timeout:
			close(release)
			t.Fatalf("only %d of %d safe calls entered before release", len(seen), len(calls))
		}
	}
	close(release)

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("runTools: %v", res.err)
		}
		if len(res.msgs) != len(calls) {
			t.Fatalf("results = %d, want %d", len(res.msgs), len(calls))
		}
		for i, msg := range res.msgs {
			if len(msg.Content) != 1 {
				t.Fatalf("result %d has %d blocks, want 1", i, len(msg.Content))
			}
			block := msg.Content[0]
			if block.ToolUseID != calls[i].ID {
				t.Errorf("result %d id = %q, want %q", i, block.ToolUseID, calls[i].ID)
			}
			if want := fmt.Sprintf("out-%d", i); block.Text != want {
				t.Errorf("result %d text = %q, want %q", i, block.Text, want)
			}
			if block.IsError {
				t.Errorf("result %d is an error: %q", i, block.Text)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runTools did not finish after the calls were released")
	}

	if got := inFlight.Load(); got != 0 {
		t.Errorf("in-flight count = %d, want 0", got)
	}
	if got := base.callCount(); got != len(calls) {
		t.Errorf("the tool ran %d times, want %d", got, len(calls))
	}
}

func TestRunToolsRunsUnsafeCallsSerially(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	tool := &probeTool{name: "probe"}
	tool.onRun = func(_ context.Context, args map[string]any) (string, error) {
		cur := inFlight.Add(1)
		for {
			old := maxInFlight.Load()
			if cur <= old || maxInFlight.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		return "out-" + fmt.Sprint(args["n"]), nil
	}
	loop := New(Options{
		Tools:      tools.NewRegistry(tool),
		Permission: &countingPermission{decision: permission.Allow},
	})

	calls := make([]provider.Content, 3)
	for i := range calls {
		calls[i] = provider.Content{
			Type:  provider.BlockToolUse,
			ID:    fmt.Sprintf("call-%d", i),
			Name:  "probe",
			Input: map[string]any{"n": fmt.Sprint(i)},
		}
	}

	msgs, err := loop.runTools(context.Background(), calls)
	if err != nil {
		t.Fatalf("runTools: %v", err)
	}
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("max in-flight calls = %d, want 1: an unsafe tool ran concurrently", got)
	}
	if got := inFlight.Load(); got != 0 {
		t.Errorf("in-flight count = %d, want 0", got)
	}
	if len(msgs) != len(calls) {
		t.Fatalf("results = %d, want %d", len(msgs), len(calls))
	}
	for i, msg := range msgs {
		block := msg.Content[0]
		if block.ToolUseID != calls[i].ID {
			t.Errorf("result %d id = %q, want %q", i, block.ToolUseID, calls[i].ID)
		}
		if want := fmt.Sprintf("out-%d", i); block.Text != want {
			t.Errorf("result %d text = %q, want %q", i, block.Text, want)
		}
	}
	if got := tool.callCount(); got != len(calls) {
		t.Errorf("the tool ran %d times, want %d", got, len(calls))
	}
}

func TestRunToolsMixedBatchPreservesOrder(t *testing.T) {
	safeBase := &probeTool{name: "safe_probe"}
	safeBase.onRun = func(_ context.Context, args map[string]any) (string, error) {
		return "safe-" + fmt.Sprint(args["n"]), nil
	}
	unsafeBase := &probeTool{name: "unsafe_probe"}
	unsafeBase.onRun = func(_ context.Context, args map[string]any) (string, error) {
		return "unsafe-" + fmt.Sprint(args["n"]), nil
	}
	safe := &safeProbeTool{probeTool: safeBase}

	loop := New(Options{
		Tools:      tools.NewRegistry(safe, unsafeBase),
		Permission: &countingPermission{decision: permission.Allow},
	})
	calls := []provider.Content{
		{Type: provider.BlockToolUse, ID: "call-0", Name: "safe_probe", Input: map[string]any{"n": "0"}},
		{Type: provider.BlockToolUse, ID: "call-1", Name: "safe_probe", Input: map[string]any{"n": "1"}},
		{Type: provider.BlockToolUse, ID: "call-2", Name: "unsafe_probe", Input: map[string]any{"n": "2"}},
		{Type: provider.BlockToolUse, ID: "call-3", Name: "safe_probe", Input: map[string]any{"n": "3"}},
	}

	msgs, err := loop.runTools(context.Background(), calls)
	if err != nil {
		t.Fatalf("runTools: %v", err)
	}
	if len(msgs) != len(calls) {
		t.Fatalf("results = %d, want %d", len(msgs), len(calls))
	}
	wantTexts := []string{"safe-0", "safe-1", "unsafe-2", "safe-3"}
	for i, msg := range msgs {
		block := msg.Content[0]
		if block.ToolUseID != calls[i].ID {
			t.Errorf("result %d id = %q, want %q", i, block.ToolUseID, calls[i].ID)
		}
		if block.Text != wantTexts[i] {
			t.Errorf("result %d text = %q, want %q", i, block.Text, wantTexts[i])
		}
	}
	if got := safeBase.callCount(); got != 3 {
		t.Errorf("the safe tool ran %d times, want 3", got)
	}
	if got := unsafeBase.callCount(); got != 1 {
		t.Errorf("the unsafe tool ran %d times, want 1", got)
	}
}

func TestRunToolsRefusalsReportInCallOrder(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"n": map[string]any{"type": "string"},
		},
		"required": []string{"n"},
	}
	base := &probeTool{name: "probe", schema: schema}
	base.onRun = func(_ context.Context, args map[string]any) (string, error) {
		return "ran-" + fmt.Sprint(args["n"]), nil
	}
	safe := &safeProbeTool{probeTool: base}
	recorder := &eventRecorder{}
	loop := New(Options{
		Tools:      tools.NewRegistry(safe),
		Permission: &countingPermission{decision: permission.Allow},
		Recorder:   recorder,
	})
	calls := []provider.Content{
		{Type: provider.BlockToolUse, ID: "call-1", Name: "probe", Input: map[string]any{"n": "1"}},
		{Type: provider.BlockToolUse, ID: "call-2", Name: "probe", Input: map[string]any{}},
	}

	msgs, err := loop.runTools(context.Background(), calls)
	if err != nil {
		t.Fatalf("runTools: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("results = %d, want 2", len(msgs))
	}
	first := msgs[0].Content[0]
	if first.ToolUseID != "call-1" || first.IsError || first.Text != "ran-1" {
		t.Errorf("result 0 = %+v, want the approved call-1 result", first)
	}
	second := msgs[1].Content[0]
	if second.ToolUseID != "call-2" || !second.IsError || second.Text != `probe: missing required argument "n"` {
		t.Errorf("result 1 = %+v, want the validation refusal of call-2", second)
	}

	recorder.mu.Lock()
	events := append([]session.Event(nil), recorder.events...)
	recorder.mu.Unlock()
	var got []string
	for _, ev := range events {
		switch ev.Type {
		case session.EventToolCall, session.EventToolResult:
			id := ""
			if ev.Tool != nil {
				id = ev.Tool.ID
			}
			got = append(got, string(ev.Type)+":"+id)
		}
	}
	want := []string{
		"tool_call:call-1",
		"tool_call:call-2",
		"tool_result:call-1",
		"tool_result:call-2",
	}
	if len(got) != len(want) {
		t.Fatalf("recorded tool events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("recorded event %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestSuggestionForDeferredTools(t *testing.T) {
	const deferredHint = `; the tool "srv_tool" exists but is not loaded; call search_tools to load its schema first`

	cases := []struct {
		name   string
		tool   *probeTool
		loaded []string
		query  string
		want   string
	}{
		{
			name:  "bare name of an unloaded deferred tool points at search_tools",
			tool:  &probeTool{name: "srv_tool", display: "srv/tool", deferred: true},
			query: "tool",
			want:  deferredHint,
		},
		{
			name:  "display name of an unloaded deferred tool points at search_tools",
			tool:  &probeTool{name: "srv_tool", display: "srv/tool", deferred: true},
			query: "srv/tool",
			want:  deferredHint,
		},
		{
			name:   "loaded deferred tool keeps the suffix hint",
			tool:   &probeTool{name: "srv_tool", display: "srv/tool", deferred: true},
			loaded: []string{"srv_tool"},
			query:  "tool",
			want:   `; the tool is called "srv_tool"`,
		},
		{
			name:   "loaded deferred tool called by its display name names the wire name",
			tool:   &probeTool{name: "srv_tool", display: "srv/tool", deferred: true},
			loaded: []string{"srv_tool"},
			query:  "srv/tool",
			want:   `; the tool is called "srv_tool"`,
		},
		{
			name:  "eager tool keeps the suffix hint",
			tool:  &probeTool{name: "fs_tool", display: "fs/tool"},
			query: "tool",
			want:  `; the tool is called "fs_tool"`,
		},
		{
			name:  "eager tool called by its display name names the wire name",
			tool:  &probeTool{name: "fs_tool", display: "fs/tool"},
			query: "fs/tool",
			want:  `; the tool is called "fs_tool"`,
		},
		{
			name:  "unknown name has no suggestion",
			tool:  &probeTool{name: "srv_tool", display: "srv/tool", deferred: true},
			query: "nope",
			want:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := New(Options{Tools: tools.NewRegistry(tc.tool)})
			if len(tc.loaded) > 0 {
				loop.MarkLoaded(tc.loaded)
			}
			if got := loop.suggestion(tc.query); got != tc.want {
				t.Errorf("suggestion(%q) = %q, want %q", tc.query, got, tc.want)
			}
		})
	}
}

func TestSearchToolsLoadsADeferredToolEndToEnd(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"marker_argument": map[string]any{
				"type":        "string",
				"description": "marker argument description",
			},
		},
	}
	deferred := &probeTool{name: "srv_tool", display: "srv/tool", deferred: true, schema: schema}
	eager := &fakeTool{name: "eager_tool"}
	registry := tools.NewRegistry(deferred, eager)
	perm := &countingPermission{decision: permission.Allow}
	loop := New(Options{Tools: registry, Permission: perm})

	if err := registry.Register(tools.NewSearchTools(
		func() []tools.Tool { return registry.List() },
		loop.MarkLoaded,
		loop.IsLoaded,
	)); err != nil {
		t.Fatalf("register search_tools: %v", err)
	}

	if got := toolDefinitionNames(loop.toolDefinitions(false)); got != "eager_tool,search_tools" {
		t.Errorf("definitions before load = %q, want only the eager tool and search_tools", got)
	}

	searchCalls := []provider.Content{{
		Type:  provider.BlockToolUse,
		ID:    "call-1",
		Name:  "search_tools",
		Input: map[string]any{"query": "srv/tool"},
	}}
	msgs, err := loop.runTools(context.Background(), searchCalls)
	if err != nil {
		t.Fatalf("runTools search_tools: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("search_tools results = %d, want 1", len(msgs))
	}
	block := msgs[0].Content[0]
	if block.IsError {
		t.Fatalf("search_tools failed: %q", block.Text)
	}
	for _, want := range []string{
		"Loaded 1 deferred tool(s)",
		tools.ThirdPartyNotice,
		"Tool: srv_tool (srv/tool)",
		"a probe tool",
		"marker_argument",
		"marker argument description",
	} {
		if !strings.Contains(block.Text, want) {
			t.Errorf("search_tools result does not contain %q:\n%s", want, block.Text)
		}
	}

	if got := toolDefinitionNames(loop.toolDefinitions(false)); got != "srv_tool,eager_tool,search_tools" {
		t.Errorf("definitions after load = %q, want srv_tool included", got)
	}
	if !loop.IsLoaded("srv_tool") {
		t.Error("IsLoaded reports false after search_tools loaded the tool")
	}

	toolCalls := []provider.Content{{
		Type:  provider.BlockToolUse,
		ID:    "call-2",
		Name:  "srv_tool",
		Input: map[string]any{"marker_argument": "x"},
	}}
	msgs, err = loop.runTools(context.Background(), toolCalls)
	if err != nil {
		t.Fatalf("runTools srv_tool: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("srv_tool results = %d, want 1", len(msgs))
	}
	block = msgs[0].Content[0]
	if block.IsError || block.Text != "ran srv_tool" {
		t.Errorf("srv_tool result = (isError=%v, %q), want %q", block.IsError, block.Text, "ran srv_tool")
	}
	if got := deferred.callCount(); got != 1 {
		t.Errorf("the deferred tool ran %d times, want 1", got)
	}

	repeated := []provider.Content{{
		Type:  provider.BlockToolUse,
		ID:    "call-3",
		Name:  "search_tools",
		Input: map[string]any{"query": "srv/tool"},
	}}
	msgs, err = loop.runTools(context.Background(), repeated)
	if err != nil {
		t.Fatalf("runTools repeated search_tools: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("repeated search_tools results = %d, want 1", len(msgs))
	}
	block = msgs[0].Content[0]
	if block.IsError {
		t.Fatalf("repeated search_tools failed: %q", block.Text)
	}
	if !strings.Contains(block.Text, "No deferred tools are left to load") {
		t.Errorf("repeated search result = %q, want the no-left-to-load text", block.Text)
	}
	if strings.Contains(block.Text, "Loaded ") {
		t.Errorf("repeated search returned a loaded tool again:\n%s", block.Text)
	}
	if got := toolDefinitionNames(loop.toolDefinitions(false)); got != "srv_tool,eager_tool,search_tools" {
		t.Errorf("definitions after repeated search = %q, want srv_tool still included", got)
	}
}

func TestASubagentLoadsADeferredToolWithItsOwnSearchTools(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "load and call the deferred tool"),
		toolUseResponse("call-2", "search_tools", map[string]any{"query": "srv/tool"}),
		toolUseResponse("call-3", "srv_tool", map[string]any{}),
		textResponse("the child used the deferred tool"),
		textResponse("the parent is done"),
	}}

	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"child_marker": map[string]any{
				"type":        "string",
				"description": "child schema marker",
			},
		},
	}
	deferred := &probeTool{name: "srv_tool", display: "srv/tool", deferred: true, schema: schema}
	eager := &fakeTool{name: "eager_tool"}
	registry := tools.NewRegistry(deferred, eager)
	agents := agentRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Loads and calls a deferred tool\n---\n\nYou review code.\n")
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
		Subagents:  agents,
	})
	if err := registry.Register(tools.NewSearchTools(
		func() []tools.Tool { return registry.List() },
		loop.MarkLoaded,
		loop.IsLoaded,
	)); err != nil {
		t.Fatalf("register search_tools: %v", err)
	}
	if err := registry.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register task: %v", err)
	}

	if _, err := loop.Run(context.Background(), "use the deferred tool"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) != 5 {
		t.Fatalf("provider requests = %d, want 5 (parent, child search, child call, child end, parent end)", len(prov.requests))
	}

	if hasTool(prov.requests[1], "srv_tool") {
		t.Error("the child was offered srv_tool before search_tools loaded it")
	}
	if !hasTool(prov.requests[1], "search_tools") {
		t.Error("the child has no own search_tools")
	}
	if !hasTool(prov.requests[2], "srv_tool") {
		t.Error("the child was not offered srv_tool after search_tools loaded it")
	}
	searchResult := lastToolResult(t, prov.requests[2])
	if searchResult.IsError {
		t.Fatalf("the child search_tools failed: %q", searchResult.Text)
	}
	for _, want := range []string{
		tools.ThirdPartyNotice,
		"Tool: srv_tool (srv/tool)",
		"child_marker",
		"child schema marker",
	} {
		if !strings.Contains(searchResult.Text, want) {
			t.Errorf("the child search result does not contain %q:\n%s", want, searchResult.Text)
		}
	}

	toolResult := lastToolResult(t, prov.requests[3])
	if toolResult.IsError || toolResult.Text != "ran srv_tool" {
		t.Errorf("the child srv_tool result = (isError=%v, %q), want %q", toolResult.IsError, toolResult.Text, "ran srv_tool")
	}
	if got := deferred.callCount(); got != 1 {
		t.Errorf("the deferred tool ran %d times, want 1", got)
	}

	// The loaded set of the child is its own: the parent is not offered the
	// tool the child loaded.
	if hasTool(prov.requests[4], "srv_tool") {
		t.Error("the parent was offered srv_tool after only the child loaded it")
	}
	if loop.IsLoaded("srv_tool") {
		t.Error("the child's search_tools marked the loaded set of the parent")
	}
}

func TestRequestBlocksIncludesDeferredCatalog(t *testing.T) {
	cases := []struct {
		name          string
		deferredBlock func() string
		want          []string
	}{
		{
			name:          "between memory and skill",
			deferredBlock: func() string { return "deferred catalog" },
			want:          []string{"static", "\nmemory", "\ndeferred catalog", "skill body"},
		},
		{
			name:          "empty catalog is omitted",
			deferredBlock: func() string { return "" },
			want:          []string{"static", "\nmemory", "skill body"},
		},
		{
			name: "nil deferred block",
			want: []string{"static", "\nmemory", "skill body"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := New(Options{
				SystemBlocks:  []provider.SystemBlock{{Text: "static"}},
				MemoryBlock:   func() string { return "memory" },
				DeferredBlock: tc.deferredBlock,
			})
			var got []string
			for _, block := range loop.systemBlocks {
				got = append(got, block.Text)
			}
			got = append(got, loop.trailingTexts("skill body")...)
			if len(got) != len(tc.want) {
				t.Fatalf("blocks = %q, want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("block %d = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

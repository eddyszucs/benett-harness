package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestSetModelWithinProvider switches the model of a loop and recomputes the
// context budget of the calls that follow.
func TestSetModelWithinProvider(t *testing.T) {
	prov := &fakeProvider{}
	windows := func(model string) int {
		switch {
		case strings.Contains(model, "opus"):
			return 180_000
		case strings.Contains(model, "haiku"):
			return 100_000
		default:
			return 200_000
		}
	}
	loop := New(Options{
		Provider:      prov,
		Tools:         tools.NewRegistry(),
		Model:         "claude-sonnet-4-5",
		ProviderName:  "anthropic",
		ContextWindow: 200_000,
		Windows:       windows,
	})
	if got := loop.minGrowth; got != 20_000 {
		t.Fatalf("minGrowth = %d, want 20000", got)
	}

	prev, window, err := loop.SetModel("claude-opus-4-1")
	if err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if prev != "anthropic/claude-sonnet-4-5" {
		t.Errorf("prev = %q, want the previous qualified model", prev)
	}
	if window != 180_000 {
		t.Errorf("window = %d, want 180000", window)
	}
	if got := loop.Model(); got != "anthropic/claude-opus-4-1" {
		t.Errorf("Model = %q, want anthropic/claude-opus-4-1", got)
	}
	if got := loop.ContextWindow(); got != 180_000 {
		t.Errorf("ContextWindow = %d, want 180000", got)
	}
	if got := loop.minGrowth; got != 18_000 {
		t.Errorf("minGrowth = %d, want 18000", got)
	}

	// A qualified name of the same provider is accepted too.
	if _, _, err := loop.SetModel("anthropic/claude-haiku-4-5"); err != nil {
		t.Fatalf("SetModel qualified same provider: %v", err)
	}
	if got := loop.Model(); got != "anthropic/claude-haiku-4-5" {
		t.Errorf("Model = %q, want anthropic/claude-haiku-4-5", got)
	}
	if got := loop.ContextWindow(); got != 100_000 {
		t.Errorf("ContextWindow = %d, want 100000", got)
	}
}

// TestSetModelBareNameKeepsTheProvider checks that a bare model switches
// within the current provider, the way it resolves at launch.
func TestSetModelBareNameKeepsTheProvider(t *testing.T) {
	loop := New(Options{
		Provider:      &fakeProvider{},
		Tools:         tools.NewRegistry(),
		Model:         "MiniMax-M3.1-Flash",
		ProviderName:  "minimax",
		ContextWindow: 1_000_000,
	})
	if _, _, err := loop.SetModel("MiniMax-M3"); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if got := loop.Model(); got != "minimax/MiniMax-M3" {
		t.Errorf("Model = %q, want minimax/MiniMax-M3", got)
	}
}

// TestSetModelRejectsUnconfiguredProviders refuses a provider that is not in
// the running registry, with a hint to run /connect for a catalog provider.
func TestSetModelRejectsUnconfiguredProviders(t *testing.T) {
	cases := []struct {
		name    string
		model   string
		wantErr string
	}{
		{name: "unknown provider", model: "nosuch/model", wantErr: "unknown provider"},
		{name: "unconfigured catalog provider", model: "openai/gpt-5", wantErr: "/connect"},
		{name: "empty model", model: "   ", wantErr: "no model"},
	}
	loop := New(Options{
		Provider:      &fakeProvider{},
		Providers:     provider.NewRegistry(map[string]provider.Provider{"anthropic": &fakeProvider{}}),
		Tools:         tools.NewRegistry(),
		Model:         "claude-sonnet-4-5",
		ProviderName:  "anthropic",
		ContextWindow: 200_000,
	})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := loop.SetModel(tc.model)
			if err == nil {
				t.Fatalf("SetModel(%q) returned no error", tc.model)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tc.wantErr)
			}
		})
	}
	if got := loop.Model(); got != "anthropic/claude-sonnet-4-5" {
		t.Errorf("a refused switch moved the model to %q", got)
	}
}

// TestSetModelSwitchesProvider routes the calls that follow through the
// provider of the new model.
func TestSetModelSwitchesProvider(t *testing.T) {
	first := &fakeProvider{responses: []*provider.Response{textResponse("from first")}}
	second := &fakeProvider{responses: []*provider.Response{textResponse("from second")}}
	loop := New(Options{
		Provider:     first,
		Providers:    provider.NewRegistry(map[string]provider.Provider{"first": first, "second": second}),
		Tools:        tools.NewRegistry(),
		Permission:   fixedManager{decision: permission.Allow},
		Model:        "m1",
		ProviderName: "first",
		Windows: func(model string) int {
			if provider.SupportsEffort(model) {
				return 1
			}
			return 0
		},
	})

	if _, _, err := loop.SetModel("second/o1"); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	resp, err := loop.Run(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "from second" {
		t.Errorf("answer = %q, want the response of the second provider", resp.Text())
	}
	if len(first.requests) != 0 {
		t.Errorf("the first provider got %d requests, want none", len(first.requests))
	}
	if len(second.requests) != 1 || second.requests[0].Model != "o1" {
		t.Errorf("the second provider requests = %+v, want one for o1", second.requests)
	}
	if got := loop.ContextWindow(); got != 1 {
		t.Errorf("window = %d, want 1 from the windows func", got)
	}
}

func TestSetEffortValidationAndSupportMatrix(t *testing.T) {
	models := []struct {
		provider  string
		model     string
		supported bool
	}{
		{provider: "anthropic", model: "claude-sonnet-4-5", supported: true},
		{provider: "openai", model: "gpt-5", supported: true},
		{provider: "openai", model: "o1", supported: true},
		// The snapshot reports MiniMax-M3.1-Flash as an effort model.
		{provider: "minimax", model: "MiniMax-M3.1-Flash", supported: true},
		{provider: "openai", model: "gpt-4o", supported: false},
	}
	for _, tc := range models {
		t.Run(tc.model, func(t *testing.T) {
			loop := New(Options{Provider: &fakeProvider{}, ProviderName: tc.provider, Model: tc.model})
			supported, err := loop.SetEffort("high")
			if err != nil {
				t.Fatalf("SetEffort: %v", err)
			}
			if supported != tc.supported {
				t.Errorf("supported = %v, want %v", supported, tc.supported)
			}
			if got := loop.Effort(); got != "high" {
				t.Errorf("Effort = %q, want high even when unsupported", got)
			}
		})
	}

	loop := New(Options{Provider: &fakeProvider{}, ProviderName: "anthropic", Model: "claude-sonnet-4-5"})
	if _, err := loop.SetEffort("extreme"); err == nil {
		t.Fatal("SetEffort accepted an unknown level")
	}
	if got := loop.Effort(); got != "" {
		t.Errorf("a refused level changed the effort to %q", got)
	}
	if _, err := loop.SetEffort("off"); err != nil {
		t.Fatalf("SetEffort(off): %v", err)
	}
	if got := loop.Effort(); got != "" {
		t.Errorf("effort after off = %q, want empty", got)
	}
	supported, err := loop.SetEffort("LOW")
	if err != nil || !supported {
		t.Fatalf("SetEffort(LOW) = %v, %v; want true, nil", supported, err)
	}
	if got := loop.Effort(); got != "low" {
		t.Errorf("effort = %q, want low", got)
	}
}

// TestSetEffortStoresExtendedVocabulary checks that SetEffort stores the
// normalized request across the extended effort vocabulary (none, minimal,
// xhigh, max) and that legacy high/off keep their old behavior.
func TestSetEffortStoresExtendedVocabulary(t *testing.T) {
	cases := []struct {
		name          string
		provider      string
		model         string
		level         string
		wantStored    string
		wantSupported bool
	}{
		{name: "none is stored on a model that supports it", provider: "openai", model: "gpt-5.6", level: "none", wantStored: "none", wantSupported: true},
		{name: "minimal is stored even when clamped to none", provider: "openai", model: "gpt-5.6", level: "minimal", wantStored: "minimal", wantSupported: true},
		{name: "xhigh is accepted on opus-4-8", provider: "anthropic", model: "claude-opus-4-8", level: "xhigh", wantStored: "xhigh", wantSupported: true},
		{name: "max is accepted on opus-4-8", provider: "anthropic", model: "claude-opus-4-8", level: "max", wantStored: "max", wantSupported: true},
		{name: "legacy high unchanged", provider: "anthropic", model: "claude-sonnet-4-6", level: "high", wantStored: "high", wantSupported: true},
		{name: "legacy high upper case normalized", provider: "anthropic", model: "claude-sonnet-4-6", level: "HIGH", wantStored: "high", wantSupported: true},
		{name: "legacy off clears unchanged", provider: "anthropic", model: "claude-sonnet-4-6", level: "off", wantStored: "", wantSupported: true},
		{name: "unsupported level is still stored", provider: "minimax", model: "MiniMax-M3", level: "high", wantStored: "high", wantSupported: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := New(Options{Provider: &fakeProvider{}, ProviderName: tc.provider, Model: tc.model})
			supported, err := loop.SetEffort(tc.level)
			if err != nil {
				t.Fatalf("SetEffort(%q): %v", tc.level, err)
			}
			if supported != tc.wantSupported {
				t.Errorf("supported = %v, want %v", supported, tc.wantSupported)
			}
			if got := loop.Effort(); got != tc.wantStored {
				t.Errorf("Effort = %q, want %q", got, tc.wantStored)
			}
		})
	}
}

// TestSetModelAndSetEffortRefuseWhileBusy checks that the two setters do not
// rewrite the fields of a turn that is in flight.
func TestSetModelAndSetEffortRefuseWhileBusy(t *testing.T) {
	loop := New(Options{
		Provider:     &fakeProvider{},
		Model:        "session-model",
		ProviderName: "provider",
	})
	loop.running.Store(true)
	defer loop.running.Store(false)

	if _, _, err := loop.SetModel("other-model"); !errors.Is(err, errLoopBusy) {
		t.Errorf("SetModel error = %v, want errLoopBusy", err)
	}
	if got := loop.Model(); got != "provider/session-model" {
		t.Errorf("Model = %q, want the model unchanged while busy", got)
	}
	if _, err := loop.SetEffort("high"); !errors.Is(err, errLoopBusy) {
		t.Errorf("SetEffort error = %v, want errLoopBusy", err)
	}
	if got := loop.Effort(); got != "" {
		t.Errorf("Effort = %q, want it unchanged while busy", got)
	}
}

// TestSubagentsInheritModelAndEffortAtSpawn checks that a child gets the
// model and the effort of its parent at the moment it is spawned,
// including a mid-session switch.
func TestSubagentsInheritModelAndEffortAtSpawn(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reviewer", "review the code"),
		textResponse("the child answered"),
		textResponse("the parent answered"),
	}}
	reg := tools.NewRegistry()
	agents := agentRegistry(t, "reviewer", "---\nname: reviewer\ndescription: d\n---\n\nYou review code.\n")
	loop := New(Options{
		Provider:     prov,
		Tools:        reg,
		Permission:   fixedManager{decision: permission.Allow},
		Subagents:    agents,
		Model:        "claude-sonnet-4-5",
		ProviderName: "anthropic",
	})
	if err := reg.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register the task tool: %v", err)
	}
	if _, _, err := loop.SetModel("claude-opus-4-1"); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if _, err := loop.SetEffort("high"); err != nil {
		t.Fatalf("SetEffort: %v", err)
	}
	if _, err := loop.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.requests) < 2 {
		t.Fatalf("provider got %d requests, want the parent and the child", len(prov.requests))
	}
	child := prov.requests[1]
	if child.Model != "claude-opus-4-1" {
		t.Errorf("child model = %q, want the parent's switched model", child.Model)
	}
	if child.Effort != "high" {
		t.Errorf("child effort = %q, want high", child.Effort)
	}
}

// TestRequestsCarryTheEffort checks that a normal turn and a side question
// both send the effort level of the session.
func TestRequestsCarryTheEffort(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{
		textResponse("the answer"),
		textResponse("the aside"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      tools.NewRegistry(),
		Permission: fixedManager{decision: permission.Allow},
		Model:      "claude-sonnet-4-5",
	})
	if _, err := loop.SetEffort("high"); err != nil {
		t.Fatalf("SetEffort: %v", err)
	}
	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	answer, err := loop.SideQuestion(context.Background(), "what else?")
	if err != nil {
		t.Fatalf("SideQuestion: %v", err)
	}
	if answer != "the aside" {
		t.Errorf("aside = %q, want %q", answer, "the aside")
	}
	if len(prov.requests) != 2 {
		t.Fatalf("provider got %d requests, want 2", len(prov.requests))
	}
	for i, req := range prov.requests {
		if req.Effort != "high" {
			t.Errorf("request %d effort = %q, want high", i, req.Effort)
		}
	}

	if _, err := loop.SetEffort("off"); err != nil {
		t.Fatalf("SetEffort(off): %v", err)
	}
	prov.responses = append(prov.responses, textResponse("again"))
	if _, err := loop.Run(context.Background(), "again"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	last := prov.requests[len(prov.requests)-1]
	if last.Effort != "" {
		t.Errorf("request effort after off = %q, want empty", last.Effort)
	}
}

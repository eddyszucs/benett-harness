package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// modelWindows is the windows lookup used by the context-window tests.
func modelWindows(model string) int {
	switch {
	case strings.Contains(model, "opus"):
		return 180_000
	case strings.Contains(model, "haiku"):
		return 100_000
	default:
		return 100_000
	}
}

// TestSetContextWindow checks that a positive override sets the effective
// window and the growth margin, that zero clears the override and
// re-resolves through the windows lookup, and that negative and busy calls
// are refused without changing the state.
func TestSetContextWindow(t *testing.T) {
	t.Run("set and clear re-resolves through windows", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			Model:         "claude-sonnet-4-5",
			ProviderName:  "anthropic",
			ContextWindow: 200_000,
			Windows:       modelWindows,
		})

		effective, err := loop.SetContextWindow(50_000)
		if err != nil {
			t.Fatalf("SetContextWindow(50000): %v", err)
		}
		if effective != 50_000 {
			t.Errorf("effective = %d, want 50000", effective)
		}
		if got := loop.ContextWindow(); got != 50_000 {
			t.Errorf("ContextWindow = %d, want 50000", got)
		}
		if got := loop.ContextOverride(); got != 50_000 {
			t.Errorf("ContextOverride = %d, want 50000", got)
		}
		if got := loop.minGrowth; got != 5_000 {
			t.Errorf("minGrowth = %d, want 5000", got)
		}

		effective, err = loop.SetContextWindow(0)
		if err != nil {
			t.Fatalf("SetContextWindow(0): %v", err)
		}
		if effective != 100_000 {
			t.Errorf("effective after clear = %d, want 100000 from windows", effective)
		}
		if got := loop.ContextWindow(); got != 100_000 {
			t.Errorf("ContextWindow after clear = %d, want 100000", got)
		}
		if got := loop.ContextOverride(); got != 0 {
			t.Errorf("ContextOverride after clear = %d, want 0", got)
		}
		if got := loop.minGrowth; got != 10_000 {
			t.Errorf("minGrowth after clear = %d, want 10000", got)
		}
	})

	t.Run("clear without a windows lookup falls back to the base window", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			Model:         "claude-sonnet-4-5",
			ProviderName:  "anthropic",
			ContextWindow: 200_000,
		})

		if _, err := loop.SetContextWindow(50_000); err != nil {
			t.Fatalf("SetContextWindow(50000): %v", err)
		}
		effective, err := loop.SetContextWindow(0)
		if err != nil {
			t.Fatalf("SetContextWindow(0): %v", err)
		}
		if effective != 200_000 {
			t.Errorf("effective after clear = %d, want the base window 200000", effective)
		}
		if got := loop.ContextWindow(); got != 200_000 {
			t.Errorf("ContextWindow after clear = %d, want 200000", got)
		}
		if got := loop.ContextOverride(); got != 0 {
			t.Errorf("ContextOverride after clear = %d, want 0", got)
		}
		if got := loop.minGrowth; got != 20_000 {
			t.Errorf("minGrowth after clear = %d, want 20000", got)
		}
	})

	t.Run("negative refused", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			Model:         "claude-sonnet-4-5",
			ProviderName:  "anthropic",
			ContextWindow: 200_000,
		})
		if _, err := loop.SetContextWindow(50_000); err != nil {
			t.Fatalf("SetContextWindow(50000): %v", err)
		}

		effective, err := loop.SetContextWindow(-1)
		if err == nil {
			t.Fatal("SetContextWindow(-1) returned no error")
		}
		if !strings.Contains(err.Error(), "invalid context window -1") {
			t.Errorf("error = %q, want it to name the invalid value", err)
		}
		if !strings.Contains(err.Error(), "0/auto") {
			t.Errorf("error = %q, want it to say how to clear the override", err)
		}
		if effective != 0 {
			t.Errorf("effective = %d, want 0 on error", effective)
		}
		if got := loop.ContextWindow(); got != 50_000 {
			t.Errorf("a refused override changed the window to %d", got)
		}
		if got := loop.ContextOverride(); got != 50_000 {
			t.Errorf("a refused override changed the override to %d", got)
		}
		if got := loop.minGrowth; got != 5_000 {
			t.Errorf("a refused override changed minGrowth to %d", got)
		}
	})

	t.Run("refused while busy", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			Model:         "claude-sonnet-4-5",
			ProviderName:  "anthropic",
			ContextWindow: 200_000,
		})
		loop.running.Store(true)
		defer loop.running.Store(false)

		effective, err := loop.SetContextWindow(50_000)
		if !errors.Is(err, errLoopBusy) {
			t.Fatalf("SetContextWindow error = %v, want errLoopBusy", err)
		}
		if effective != 0 {
			t.Errorf("effective = %d, want 0 on error", effective)
		}
		if got := loop.ContextWindow(); got != 200_000 {
			t.Errorf("a refused override changed the window to %d", got)
		}
		if got := loop.ContextOverride(); got != 0 {
			t.Errorf("a refused override changed the override to %d", got)
		}
	})
}

// TestOptionsContextWindowOverride checks that a positive ContextWindowOverride
// wins over ContextWindow at construction, drives minGrowth, and that zero or
// negative values mean no override.
func TestOptionsContextWindowOverride(t *testing.T) {
	cases := []struct {
		name         string
		override     int
		wantWindow   int
		wantOverride int
		wantMinGrow  int
	}{
		{name: "positive override wins", override: 32_000, wantWindow: 32_000, wantOverride: 32_000, wantMinGrow: 3_200},
		{name: "zero means none", override: 0, wantWindow: 200_000, wantOverride: 0, wantMinGrow: 20_000},
		{name: "negative means none", override: -5, wantWindow: 200_000, wantOverride: 0, wantMinGrow: 20_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := New(Options{
				Provider:              &fakeProvider{},
				Model:                 "claude-sonnet-4-5",
				ProviderName:          "anthropic",
				ContextWindow:         200_000,
				ContextWindowOverride: tc.override,
			})
			if got := loop.ContextWindow(); got != tc.wantWindow {
				t.Errorf("ContextWindow = %d, want %d", got, tc.wantWindow)
			}
			if got := loop.ContextOverride(); got != tc.wantOverride {
				t.Errorf("ContextOverride = %d, want %d", got, tc.wantOverride)
			}
			if got := loop.minGrowth; got != tc.wantMinGrow {
				t.Errorf("minGrowth = %d, want %d", got, tc.wantMinGrow)
			}
		})
	}
}

// TestSetModelWithContextOverride checks that an explicit context-window
// override survives a model switch, while a session without an override
// re-resolves the window of the new model.
func TestSetModelWithContextOverride(t *testing.T) {
	t.Run("override survives a switch", func(t *testing.T) {
		loop := New(Options{
			Provider:              &fakeProvider{},
			Model:                 "claude-sonnet-4-5",
			ProviderName:          "anthropic",
			ContextWindow:         200_000,
			ContextWindowOverride: 32_000,
			Windows:               modelWindows,
		})

		_, window, err := loop.SetModel("claude-opus-4-1")
		if err != nil {
			t.Fatalf("SetModel: %v", err)
		}
		if window != 32_000 {
			t.Errorf("window = %d, want the override 32000", window)
		}
		if got := loop.ContextWindow(); got != 32_000 {
			t.Errorf("ContextWindow = %d, want 32000", got)
		}
		if got := loop.ContextOverride(); got != 32_000 {
			t.Errorf("ContextOverride = %d, want 32000", got)
		}
		if got := loop.minGrowth; got != 3_200 {
			t.Errorf("minGrowth = %d, want 3200", got)
		}
	})

	t.Run("without override the switch re-resolves", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			Model:         "claude-sonnet-4-5",
			ProviderName:  "anthropic",
			ContextWindow: 200_000,
			Windows:       modelWindows,
		})

		_, window, err := loop.SetModel("claude-opus-4-1")
		if err != nil {
			t.Fatalf("SetModel: %v", err)
		}
		if window != 180_000 {
			t.Errorf("window = %d, want 180000 from windows", window)
		}
		if got := loop.ContextWindow(); got != 180_000 {
			t.Errorf("ContextWindow = %d, want 180000", got)
		}
		if got := loop.ContextOverride(); got != 0 {
			t.Errorf("ContextOverride = %d, want 0", got)
		}
		if got := loop.minGrowth; got != 18_000 {
			t.Errorf("minGrowth = %d, want 18000", got)
		}
	})

	t.Run("clear after a switch resolves the new model", func(t *testing.T) {
		loop := New(Options{
			Provider:              &fakeProvider{},
			Model:                 "claude-sonnet-4-5",
			ProviderName:          "anthropic",
			ContextWindow:         200_000,
			ContextWindowOverride: 32_000,
			Windows:               modelWindows,
		})

		if _, _, err := loop.SetModel("claude-opus-4-1"); err != nil {
			t.Fatalf("SetModel: %v", err)
		}
		effective, err := loop.SetContextWindow(0)
		if err != nil {
			t.Fatalf("SetContextWindow(0): %v", err)
		}
		if effective != 180_000 {
			t.Errorf("effective after clear = %d, want 180000 from windows of the new model", effective)
		}
		if got := loop.ContextWindow(); got != 180_000 {
			t.Errorf("ContextWindow after clear = %d, want 180000", got)
		}
		if got := loop.ContextOverride(); got != 0 {
			t.Errorf("ContextOverride after clear = %d, want 0", got)
		}
	})
}

// TestSubagentInheritsContextOverride checks that a child gets the effective
// context-window override of its parent, including when the definition asks
// for a model with a window of its own.
func TestSubagentInheritsContextOverride(t *testing.T) {
	def := subagent.Agent{
		Name:        "reviewer",
		Description: "review code",
		Model:       "claude-opus-4-1",
		Body:        "You review code.",
	}

	t.Run("child inherits the parent override", func(t *testing.T) {
		loop := New(Options{
			Provider:              &fakeProvider{},
			Tools:                 tools.NewRegistry(),
			Model:                 "claude-sonnet-4-5",
			ProviderName:          "anthropic",
			ContextWindow:         200_000,
			ContextWindowOverride: 32_000,
			Windows:               modelWindows,
		})

		model, window, err := loop.runner.modelFor(def, "")
		if err != nil {
			t.Fatalf("modelFor: %v", err)
		}
		if window != 32_000 {
			t.Errorf("child modelFor window = %d, want the parent override 32000", window)
		}

		child, finish, err := loop.runner.newChild(context.Background(), def, model, window, nil, nil)
		if err != nil {
			t.Fatalf("newChild: %v", err)
		}
		if finish != nil {
			defer func() {
				if _, err := finish(); err != nil {
					t.Errorf("finish: %v", err)
				}
			}()
		}
		if got := child.ContextWindow(); got != 32_000 {
			t.Errorf("child ContextWindow = %d, want 32000", got)
		}
		if got := child.ContextOverride(); got != 32_000 {
			t.Errorf("child ContextOverride = %d, want 32000", got)
		}
		if got := child.minGrowth; got != 3_200 {
			t.Errorf("child minGrowth = %d, want 3200", got)
		}
	})

	t.Run("without override the child model window wins", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			Tools:         tools.NewRegistry(),
			Model:         "claude-sonnet-4-5",
			ProviderName:  "anthropic",
			ContextWindow: 200_000,
			Windows:       modelWindows,
		})

		_, window, err := loop.runner.modelFor(def, "")
		if err != nil {
			t.Fatalf("modelFor: %v", err)
		}
		if window != 180_000 {
			t.Errorf("child modelFor window = %d, want 180000 from windows", window)
		}
	})

	t.Run("nil override getter is safe", func(t *testing.T) {
		runner := &SubagentRunner{
			model:         func() string { return "claude-sonnet-4-5" },
			providerName:  func() string { return "anthropic" },
			contextWindow: func() int { return 200_000 },
			windows:       modelWindows,
		}
		_, window, err := runner.modelFor(def, "")
		if err != nil {
			t.Fatalf("modelFor: %v", err)
		}
		if window != 180_000 {
			t.Errorf("window = %d, want 180000 from windows", window)
		}
	})
}

// TestWindowCallbacksReceiveQualifiedModelNames checks that the windows and
// input-window callbacks are asked with a qualified model id even when a
// skill, command or subagent names a bare model override, so the callbacks
// resolve the session provider's own catalog entry.
func TestWindowCallbacksReceiveQualifiedModelNames(t *testing.T) {
	var windowCalls, inputCalls []string
	windows := func(model string) int {
		windowCalls = append(windowCalls, model)
		if model == "zai/glm-5.4" {
			return 900_000
		}
		return 0
	}
	input := func(model string) int {
		inputCalls = append(inputCalls, model)
		if model == "zai/glm-5.4" {
			return 400_000
		}
		return 0
	}
	loop := New(Options{
		Provider:      &fakeProvider{},
		ProviderName:  "zai",
		Model:         "glm-5.4",
		ContextWindow: 1_000_000,
		Windows:       windows,
		InputWindow:   input,
	})

	// The compaction window path asks InputWindow with the qualified id.
	if got := loop.compactionWindowFor("glm-5.4", 1_000_000); got != 400_000 {
		t.Errorf("compactionWindowFor = %d, want 400000 from the qualified input lookup", got)
	}
	if last := lastModelCall(inputCalls); last != "zai/glm-5.4" {
		t.Errorf("inputWindow calls = %v, want zai/glm-5.4", inputCalls)
	}

	// A skill or command override names the model bare.
	_, window, err := loop.modelFor(skills.Invocation{}, "glm-5.4")
	if err != nil {
		t.Fatalf("modelFor: %v", err)
	}
	if last := lastModelCall(windowCalls); last != "zai/glm-5.4" {
		t.Errorf("modelFor windows calls = %v, want zai/glm-5.4", windowCalls)
	}
	if window != 900_000 {
		t.Errorf("modelFor window = %d, want 900000 from the qualified lookup", window)
	}

	// A subagent definition names its model bare too.
	def := subagent.Agent{Name: "reviewer", Model: "glm-5.4", Body: "You review code."}
	_, window, err = loop.runner.modelFor(def, "")
	if err != nil {
		t.Fatalf("runner modelFor: %v", err)
	}
	if window != 900_000 {
		t.Errorf("runner modelFor window = %d, want 900000 from the qualified lookup", window)
	}
	if last := lastModelCall(windowCalls); last != "zai/glm-5.4" {
		t.Errorf("runner windows calls = %v, want zai/glm-5.4", windowCalls)
	}

	// Without a known provider the name is passed through unchanged.
	bare := New(Options{
		Provider:      &fakeProvider{},
		Model:         "glm-5.4",
		ContextWindow: 1_000_000,
		Windows:       windows,
	})
	if _, _, err := bare.modelFor(skills.Invocation{}, "glm-5.4"); err != nil {
		t.Fatalf("bare modelFor: %v", err)
	}
	if last := lastModelCall(windowCalls); last != "glm-5.4" {
		t.Errorf("bare provider windows calls = %v, want the bare name", windowCalls)
	}
}

// TestWindowCallbacksQualifyOpenRouterVendorModelIDs checks that a
// vendor-prefixed model id of an OpenRouter session is qualified with the
// session provider before the window callbacks are asked, and that an id
// already carrying that prefix is not prefixed twice. The chosen model exists
// in the snapshot only as openrouter/amazon/ergo-1.0:tee, so the unqualified
// lookup fails and the callbacks would otherwise fall back to the provider
// table.
func TestWindowCallbacksQualifyOpenRouterVendorModelIDs(t *testing.T) {
	const (
		providerName = "openrouter"
		vendorModel  = "amazon/ergo-1.0:tee"
		qualified    = providerName + "/" + vendorModel
	)
	if window, ok := provider.CatalogWindow(providerName, vendorModel); !ok || window != 1_048_576 {
		t.Fatalf("snapshot probe: openrouter/%s window = %d ok = %v, want 1048576", vendorModel, window, ok)
	}
	if window, ok := provider.CatalogWindow("", vendorModel); ok {
		t.Fatalf("snapshot probe: unqualified %s resolved window %d; the fixture no longer demonstrates the bug", vendorModel, window)
	}

	var windowCalls, inputCalls []string
	windows := func(model string) int {
		windowCalls = append(windowCalls, model)
		if model == qualified {
			return 1_048_576
		}
		return 0
	}
	input := func(model string) int {
		inputCalls = append(inputCalls, model)
		if model == qualified {
			return 900_000
		}
		return 0
	}
	loop := New(Options{
		Provider:      &fakeProvider{},
		ProviderName:  providerName,
		Model:         vendorModel,
		ContextWindow: 128_000,
		Windows:       windows,
		InputWindow:   input,
	})

	if got := loop.Model(); got != qualified {
		t.Fatalf("Loop.Model() = %q, want %q", got, qualified)
	}
	if got := loop.qualifyModel(vendorModel); got != qualified {
		t.Errorf("qualifyModel(%q) = %q, want %q", vendorModel, got, qualified)
	}
	if got := loop.qualifyModel(qualified); got != qualified {
		t.Errorf("qualifyModel(%q) = %q, want it unchanged", qualified, got)
	}
	if got := loop.qualifyModel(loop.Model()); got != qualified {
		t.Errorf("qualifyModel(Loop.Model()) = %q, want %q", got, qualified)
	}

	// modelFor strips the session provider for the wire model and asks the
	// windows callback with the qualified id.
	model, window, err := loop.modelFor(skills.Invocation{}, qualified)
	if err != nil {
		t.Fatalf("modelFor: %v", err)
	}
	if model != vendorModel {
		t.Errorf("modelFor model = %q, want %q", model, vendorModel)
	}
	if window != 1_048_576 {
		t.Errorf("modelFor window = %d, want 1048576 from the qualified lookup", window)
	}
	if last := lastModelCall(windowCalls); last != qualified {
		t.Errorf("modelFor windows calls = %v, want %q", windowCalls, qualified)
	}

	// Run computes the compaction window from the wire model ("amazon/...")
	// and compactionWindowFor qualifies it before asking InputWindow; an
	// already qualified id is not prefixed twice.
	if got := loop.compactionWindowFor(vendorModel, 1_048_576); got != 900_000 {
		t.Errorf("compactionWindowFor(%q) = %d, want 900000", vendorModel, got)
	}
	if last := lastModelCall(inputCalls); last != qualified {
		t.Errorf("InputWindow calls = %v, want %q", inputCalls, qualified)
	}
	if got := loop.compactionWindowFor(qualified, 1_048_576); got != 900_000 {
		t.Errorf("compactionWindowFor(%q) = %d, want 900000", qualified, got)
	}
	if last := lastModelCall(inputCalls); last != qualified {
		t.Errorf("InputWindow calls = %v, want %q", inputCalls, qualified)
	}

	// SetModel with a qualified model gives the windows callback the same
	// single-prefixed id.
	if _, _, err := loop.SetModel(qualified); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if got := loop.Model(); got != qualified {
		t.Errorf("Model after SetModel = %q, want %q", got, qualified)
	}
	if last := lastModelCall(windowCalls); last != qualified {
		t.Errorf("SetModel windows calls = %v, want %q", windowCalls, qualified)
	}

	// The subagent runner qualifies its model overrides the same way.
	if got := loop.runner.qualifyModel(vendorModel); got != qualified {
		t.Errorf("runner.qualifyModel(%q) = %q, want %q", vendorModel, got, qualified)
	}
	if got := loop.runner.qualifyModel(qualified); got != qualified {
		t.Errorf("runner.qualifyModel(%q) = %q, want it unchanged", qualified, got)
	}
	def := subagent.Agent{Name: "reviewer", Model: qualified, Body: "You review code."}
	_, childWindow, err := loop.runner.modelFor(def, "")
	if err != nil {
		t.Fatalf("runner modelFor: %v", err)
	}
	if childWindow != 1_048_576 {
		t.Errorf("runner modelFor window = %d, want 1048576 from the qualified lookup", childWindow)
	}
	if last := lastModelCall(windowCalls); last != qualified {
		t.Errorf("runner windows calls = %v, want %q", windowCalls, qualified)
	}

	// Usage attribution follows the same rule for the loop and the runner.
	if got := loop.qualifiedModel(vendorModel); got != qualified {
		t.Errorf("loop.qualifiedModel(%q) = %q, want %q", vendorModel, got, qualified)
	}
	if got := loop.qualifiedModel(qualified); got != qualified {
		t.Errorf("loop.qualifiedModel(%q) = %q, want it unchanged", qualified, got)
	}
	if got := loop.runner.qualifiedModel(vendorModel); got != qualified {
		t.Errorf("runner.qualifiedModel(%q) = %q, want %q", vendorModel, got, qualified)
	}
	if got := loop.runner.qualifiedModel(qualified); got != qualified {
		t.Errorf("runner.qualifiedModel(%q) = %q, want it unchanged", qualified, got)
	}
}

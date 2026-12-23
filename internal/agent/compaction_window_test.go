package agent

import "testing"

// TestCompactionWindowIsMinOfInputAndContext checks that the compaction
// window is min(input, context) while ContextWindow keeps the context
// semantics, across New, SetContextWindow and SetModel.
func TestCompactionWindowIsMinOfInputAndContext(t *testing.T) {
	t.Run("input limit caps compaction but not ContextWindow", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			ProviderName:  "openai",
			Model:         "gpt-5.6",
			ContextWindow: 1_050_000,
			InputWindow: func(model string) int {
				if model == "openai/gpt-5.6" {
					return 922_000
				}
				return 0
			},
		})

		if got := loop.ContextWindow(); got != 1_050_000 {
			t.Errorf("ContextWindow = %d, want 1050000", got)
		}
		if got := loop.compactionWindow; got != 922_000 {
			t.Errorf("compactionWindow = %d, want 922000 (min(922000, 1050000))", got)
		}

		// Raising the context window above the input limit keeps the
		// compaction window capped at the input limit.
		effective, err := loop.SetContextWindow(2_000_000)
		if err != nil {
			t.Fatalf("SetContextWindow: %v", err)
		}
		if effective != 2_000_000 {
			t.Errorf("effective = %d, want 2000000", effective)
		}
		if got := loop.ContextWindow(); got != 2_000_000 {
			t.Errorf("ContextWindow = %d, want 2000000", got)
		}
		if got := loop.compactionWindow; got != 922_000 {
			t.Errorf("compactionWindow = %d, want 922000", got)
		}

		// The context override survives the switch; the new model has no
		// input limit, so compaction follows the context window again.
		prev, window, err := loop.SetModel("gpt-5.4")
		if err != nil {
			t.Fatalf("SetModel: %v", err)
		}
		if prev != "openai/gpt-5.6" {
			t.Errorf("prev = %q, want openai/gpt-5.6", prev)
		}
		if window != 2_000_000 {
			t.Errorf("window = %d, want 2000000 from the override", window)
		}
		if got := loop.ContextWindow(); got != 2_000_000 {
			t.Errorf("ContextWindow after switch = %d, want 2000000", got)
		}
		if got := loop.compactionWindow; got != 2_000_000 {
			t.Errorf("compactionWindow after switch = %d, want 2000000", got)
		}
	})

	t.Run("context window below the input limit is not capped", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			ProviderName:  "openai",
			Model:         "gpt-5.6",
			ContextWindow: 1_050_000,
			InputWindow:   func(string) int { return 922_000 },
		})
		if effective, err := loop.SetContextWindow(500_000); err != nil {
			t.Fatalf("SetContextWindow: %v", err)
		} else if effective != 500_000 {
			t.Errorf("effective = %d, want 500000", effective)
		}
		if got := loop.ContextWindow(); got != 500_000 {
			t.Errorf("ContextWindow = %d, want 500000", got)
		}
		if got := loop.compactionWindow; got != 500_000 {
			t.Errorf("compactionWindow = %d, want 500000 (min(922000, 500000))", got)
		}
	})

	t.Run("no input limit leaves compaction equal to the context window", func(t *testing.T) {
		cases := []struct {
			name  string
			input func(model string) int
		}{
			{name: "nil callback", input: nil},
			{name: "zero input limit", input: func(string) int { return 0 }},
			{name: "negative input limit", input: func(string) int { return -1 }},
			{name: "input limit equal to the context window", input: func(string) int { return 1_050_000 }},
			{name: "input limit larger than the context window", input: func(string) int { return 2_000_000 }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				loop := New(Options{
					Provider:      &fakeProvider{},
					ProviderName:  "openai",
					Model:         "gpt-5.6",
					ContextWindow: 1_050_000,
					InputWindow:   tc.input,
				})
				if got := loop.ContextWindow(); got != 1_050_000 {
					t.Errorf("ContextWindow = %d, want 1050000", got)
				}
				if got := loop.compactionWindow; got != 1_050_000 {
					t.Errorf("compactionWindow = %d, want 1050000", got)
				}
			})
		}
	})

	t.Run("zero context window means no compaction", func(t *testing.T) {
		loop := New(Options{
			Provider:      &fakeProvider{},
			ProviderName:  "openai",
			Model:         "gpt-5.6",
			ContextWindow: 0,
			InputWindow:   func(string) int { return 922_000 },
		})
		if got := loop.ContextWindow(); got != 0 {
			t.Errorf("ContextWindow = %d, want 0", got)
		}
		if got := loop.compactionWindow; got != 0 {
			t.Errorf("compactionWindow = %d, want 0", got)
		}
	})
}

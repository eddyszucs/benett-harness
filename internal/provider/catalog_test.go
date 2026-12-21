package provider

import "testing"

func TestCatalogWindow(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		model    string
		want     int
		ok       bool
	}{
		{name: "bare model with provider", provider: "anthropic", model: "claude-sonnet-4-5", want: 200_000, ok: true},
		{name: "qualified model", provider: "", model: "openrouter/nope", want: 0, ok: false},
		{name: "qualified catalog model", provider: "", model: "minimax/MiniMax-M3", want: 1_000_000, ok: true},
		{name: "bare model with empty provider", provider: "", model: "MiniMax-M3.1-Flash", want: 1_000_000, ok: true},
		{name: "wrong provider", provider: "openai", model: "claude-sonnet-4-5", want: 0, ok: false},
		{name: "unknown model", provider: "anthropic", model: "claude-unknown", want: 0, ok: false},
		{name: "qualified wins over provider argument", provider: "openai", model: "anthropic/claude-haiku-4-5", want: 200_000, ok: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CatalogWindow(tc.provider, tc.model)
			if ok != tc.ok || got != tc.want {
				t.Errorf("CatalogWindow(%q, %q) = (%d, %v), want (%d, %v)",
					tc.provider, tc.model, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestCatalogProvidersAreComplete(t *testing.T) {
	want := map[string]struct {
		baseURL string
		apiType string
		keyEnv  string
	}{
		"anthropic":  {"https://api.anthropic.com", "anthropic", "ANTHROPIC_API_KEY"},
		"minimax":    {"https://api.minimax.io/anthropic", "anthropic", "MINIMAX_API_KEY"},
		"openai":     {"https://api.openai.com/v1", "openai", "OPENAI_API_KEY"},
		"openrouter": {"https://openrouter.ai/api/v1", "openai", "OPENROUTER_API_KEY"},
	}
	if len(CatalogProviders) != len(want) {
		t.Fatalf("catalog has %d providers, want %d", len(CatalogProviders), len(want))
	}
	for _, cp := range CatalogProviders {
		w, ok := want[cp.Name]
		if !ok {
			t.Errorf("unexpected catalog provider %q", cp.Name)
			continue
		}
		if cp.BaseURL != w.baseURL || cp.APIType != w.apiType || cp.KeyEnv != w.keyEnv {
			t.Errorf("provider %q = %+v, want %+v", cp.Name, cp, w)
		}
		if cp.Label == "" {
			t.Errorf("provider %q has no label", cp.Name)
		}
	}
}

func TestSupportsEffortMatrix(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{model: "claude-sonnet-4-5", want: true},
		{model: "anthropic/claude-opus-4-1", want: true},
		{model: "gpt-5", want: true},
		{model: "openai/gpt-5-mini", want: true},
		{model: "o1", want: true},
		{model: "openrouter/o3-mini", want: true},
		{model: "MiniMax-M3.1-Flash", want: false},
		{model: "gpt-4o", want: false},
		{model: "custom-model", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			if got := SupportsEffort(tc.model); got != tc.want {
				t.Errorf("SupportsEffort(%q) = %v, want %v", tc.model, got, tc.want)
			}
		})
	}
}

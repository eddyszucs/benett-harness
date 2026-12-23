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
		{name: "gemini catalog model", provider: "gemini", model: "gemini-4-carbon", want: 1_000_000, ok: true},
		{name: "qualified moonshot model", provider: "", model: "moonshot/kimi-k3", want: 1_048_576, ok: true},
		{name: "ollama model is not in catalog", provider: "ollama", model: "llama3.2", want: 0, ok: false},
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
		auth    string
	}{
		"anthropic":  {"https://api.anthropic.com", "anthropic", "ANTHROPIC_API_KEY", ""},
		"minimax":    {"https://api.minimax.io/anthropic", "anthropic", "MINIMAX_API_KEY", ""},
		"openai":     {"https://api.openai.com/v1", "openai", "OPENAI_API_KEY", ""},
		"openrouter": {"https://openrouter.ai/api/v1", "openai", "OPENROUTER_API_KEY", ""},
		"gemini":     {"https://generativelanguage.googleapis.com/v1beta/openai", "openai", "GEMINI_API_KEY", ""},
		"deepseek":   {"https://api.deepseek.com", "openai", "DEEPSEEK_API_KEY", ""},
		"xai":        {"https://api.grok.com/v1", "openai", "XAI_API_KEY", ""},
		"zai":        {"https://api.z.ai/api/anthropic", "anthropic", "ZAI_API_KEY", ""},
		"qwen":       {"https://dashscope-intl.aliyuncs.com/compatible-mode/v1", "openai", "DASHSCOPE_API_KEY", ""},
		"moonshot":   {"https://api.moonshot.ai/anthropic", "anthropic", "MOONSHOT_API_KEY", ""},
		"ollama":     {"http://localhost:11434/v1", "openai", "", "none"},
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
		if cp.BaseURL != w.baseURL || cp.APIType != w.apiType || cp.KeyEnv != w.keyEnv || cp.Auth != w.auth {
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
		{model: "gemini-4-neon", want: true},
		{model: "deepseek-flash", want: true},
		{model: "grok-4.7", want: true},
		{model: "glm-5.4", want: true},
		{model: "qwen4-max", want: true},
		{model: "kimi-k3.1-pro", want: true},
		{model: "llama3.2", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			if got := SupportsEffort(tc.model); got != tc.want {
				t.Errorf("SupportsEffort(%q) = %v, want %v", tc.model, got, tc.want)
			}
		})
	}
}

func TestSupportsEffortFor(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		model    string
		want     bool
	}{
		{name: "ollama qwen tag", provider: "ollama", model: "qwen3:8b", want: false},
		{name: "ollama gpt tag", provider: "ollama", model: "gpt-5", want: false},
		{name: "xai grok", provider: "xai", model: "grok-4.7", want: true},
		{name: "deepseek other family", provider: "deepseek", model: "gpt-5", want: false},
		{name: "qwen flash", provider: "qwen", model: "qwen3.8-flash", want: true},
		{name: "anthropic claude", provider: "anthropic", model: "claude-sonnet-4-5", want: true},
		{name: "empty provider family rule", provider: "", model: "deepseek-v4-pro", want: true},
		{name: "moonshot kimi", provider: "moonshot", model: "kimi-k3", want: true},
		{name: "zai glm", provider: "zai", model: "glm-5.3", want: true},
		{name: "gemini helium", provider: "gemini", model: "gemini-helium", want: true},
		{name: "custom gateway family rule", provider: "my-gateway", model: "deepseek-flash", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SupportsEffortFor(tc.provider, tc.model); got != tc.want {
				t.Errorf("SupportsEffortFor(%q, %q) = %v, want %v", tc.provider, tc.model, got, tc.want)
			}
		})
	}
}

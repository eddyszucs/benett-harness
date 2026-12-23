package config

import "testing"

// TestDefaultShipsTheLongStandingProvidersAndOllama checks the rule of
// Default(): anthropic, minimax and openrouter are the long-standing
// backends, ollama is the local preset that needs no key, and every other
// catalog provider enters the configuration through /connect.
func TestDefaultShipsTheLongStandingProvidersAndOllama(t *testing.T) {
	cfg := Default()

	t.Run("ollama is the local preset", func(t *testing.T) {
		pc, ok := cfg.Providers["ollama"]
		if !ok {
			t.Fatal("Default() does not ship ollama")
		}
		if pc.APIType != APITypeOpenAI {
			t.Errorf("ollama api_type = %q, want %q", pc.APIType, APITypeOpenAI)
		}
		if pc.BaseURL != "http://localhost:11434/v1" {
			t.Errorf("ollama base_url = %q, want the local endpoint", pc.BaseURL)
		}
		if pc.Auth != AuthNone {
			t.Errorf("ollama auth = %q, want %q", pc.Auth, AuthNone)
		}
		if pc.RequiresAPIKey() {
			t.Error("ollama requires an API key")
		}
		if pc.APIKeyEnv != "" {
			t.Errorf("ollama api_key_env = %q, want empty", pc.APIKeyEnv)
		}
		if len(pc.Models) != 0 {
			t.Errorf("ollama models = %v, want none declared", pc.Models)
		}
	})

	t.Run("catalog-only providers are not shipped", func(t *testing.T) {
		for _, name := range []string{"openai", "gemini", "deepseek", "xai", "zai", "qwen", "moonshot"} {
			if _, ok := cfg.Providers[name]; ok {
				t.Errorf("Default() ships %q, want it catalog-only", name)
			}
		}
	})

	t.Run("the long-standing backends are untouched", func(t *testing.T) {
		cases := []struct {
			name string
			want ProviderConfig
		}{
			{
				name: "anthropic",
				want: ProviderConfig{
					APIType:   APITypeAnthropic,
					BaseURL:   "https://api.anthropic.com",
					APIKeyEnv: "ANTHROPIC_API_KEY",
				},
			},
			{
				name: "openrouter",
				want: ProviderConfig{
					APIType:   APITypeOpenAI,
					BaseURL:   "https://openrouter.ai/api/v1",
					APIKeyEnv: "OPENROUTER_API_KEY",
				},
			},
		}
		for _, tc := range cases {
			pc, ok := cfg.Providers[tc.name]
			if !ok {
				t.Errorf("Default() dropped %q", tc.name)
				continue
			}
			if pc.APIType != tc.want.APIType || pc.BaseURL != tc.want.BaseURL || pc.APIKeyEnv != tc.want.APIKeyEnv {
				t.Errorf("%s = %+v, want %+v", tc.name, pc, tc.want)
			}
			if pc.Auth != "" || len(pc.Models) != 0 {
				t.Errorf("%s = %+v, want the untouched keyed entry", tc.name, pc)
			}
		}

		minimax, ok := cfg.Providers["minimax"]
		if !ok {
			t.Fatal("Default() dropped minimax")
		}
		if minimax.APIType != APITypeAnthropic || minimax.BaseURL != "https://api.minimax.io/anthropic" || minimax.APIKeyEnv != "MINIMAX_API_KEY" {
			t.Errorf("minimax = %+v, want the untouched entry", minimax)
		}
		if len(minimax.Models) != 2 {
			t.Errorf("minimax declares %d models, want 2", len(minimax.Models))
		}
		for _, model := range []string{"MiniMax-M3", "MiniMax-M3.1-Flash"} {
			if got := minimax.Models[model].ContextWindow; got != 1_000_000 {
				t.Errorf("minimax %s window = %d, want 1000000", model, got)
			}
		}
	})

	t.Run("only these four providers are shipped", func(t *testing.T) {
		if len(cfg.Providers) != 4 {
			names := make([]string, 0, len(cfg.Providers))
			for name := range cfg.Providers {
				names = append(names, name)
			}
			t.Errorf("Default() providers = %v, want anthropic, minimax, openrouter and ollama", names)
		}
	})
}

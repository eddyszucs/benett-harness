package config

import "testing"

func TestBareModelResolvesAgainstTheDefaultProvider(t *testing.T) {
	cfg := Default()
	pc, model, err := cfg.ResolveProvider("MiniMax-M3")
	if err != nil {
		t.Fatalf("ResolveProvider: %v", err)
	}
	if pc.APIType != APITypeAnthropic {
		t.Errorf("api type = %q, want anthropic", pc.APIType)
	}
	if model != "MiniMax-M3" {
		t.Errorf("model = %q, want the bare name", model)
	}
	name, err := cfg.ProviderNameForModel("MiniMax-M3")
	if err != nil {
		t.Fatalf("ProviderNameForModel: %v", err)
	}
	if name != "minimax" {
		t.Errorf("provider = %q, want minimax", name)
	}
	if got := cfg.ContextWindowFor("MiniMax-M3"); got != 1000000 {
		t.Errorf("context window = %d, want 1000000", got)
	}
}

func TestAmbiguousBareContextWindowIsNotRandom(t *testing.T) {
	cfg := Default()
	cfg.Providers["other"] = ProviderConfig{
		APIType: APITypeOpenAI,
		BaseURL: "http://localhost:11434/v1",
		Models:  map[string]ModelConfig{"shared": {ContextWindow: 999}},
	}
	// Remove the declaration from minimax so the model is declared in two
	// providers only; the answer must not depend on map iteration order.
	cfg.Providers["minimax"] = ProviderConfig{
		APIType: APITypeAnthropic,
		BaseURL: "https://api.minimax.io/anthropic",
		Models:  map[string]ModelConfig{},
	}
	cfg.Providers["third"] = ProviderConfig{
		APIType: APITypeAnthropic,
		BaseURL: "https://third.example",
		Models:  map[string]ModelConfig{"shared": {ContextWindow: 1000}},
	}
	if got := cfg.ContextWindowFor("shared"); got != 0 {
		t.Errorf("ambiguous window = %d, want 0", got)
	}
}

func TestProviderAuthenticationCanBeDisabled(t *testing.T) {
	cfg := Default()
	pc := cfg.Providers["minimax"]
	if !pc.RequiresAPIKey() {
		t.Fatal("a cloud provider does not require a key by default")
	}
	pc.Auth = AuthNone
	if pc.RequiresAPIKey() {
		t.Fatal("auth none still requires a key")
	}
}

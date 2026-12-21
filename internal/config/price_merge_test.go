package config

import (
	"encoding/json"
	"testing"
)

func TestThePriceOfAModelSurvivesAMergeWithoutOne(t *testing.T) {
	base := ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 1000, PriceInputPerMTok: 3, PriceOutputPerMTok: 15},
		},
	}

	got := base.mergeProvider(ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 2000},
		},
	})
	if got.Models["m"].ContextWindow != 2000 {
		t.Errorf("the context window of m = %d, want 2000", got.Models["m"].ContextWindow)
	}
	if got.Models["m"].PriceInputPerMTok != 3 || got.Models["m"].PriceOutputPerMTok != 15 {
		t.Errorf("the price of m = %v/%v, want 3/15 kept across the merge",
			got.Models["m"].PriceInputPerMTok, got.Models["m"].PriceOutputPerMTok)
	}
}

func TestAnOverlayPriceWinsOverTheLowerLayer(t *testing.T) {
	base := ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {ContextWindow: 1000, PriceInputPerMTok: 3, PriceOutputPerMTok: 15},
		},
	}

	got := base.mergeProvider(ProviderConfig{
		Models: map[string]ModelConfig{
			"m": {PriceInputPerMTok: 4, PriceOutputPerMTok: 20},
		},
	})
	if got.Models["m"].PriceInputPerMTok != 4 || got.Models["m"].PriceOutputPerMTok != 20 {
		t.Errorf("the price of m = %v/%v, want 4/20",
			got.Models["m"].PriceInputPerMTok, got.Models["m"].PriceOutputPerMTok)
	}
	if got.Models["m"].ContextWindow != 1000 {
		t.Errorf("the context window of m = %d, want 1000 kept", got.Models["m"].ContextWindow)
	}
}

func TestThePriceFieldsParseFromTheConfiguration(t *testing.T) {
	var cfg Config
	body := `{"providers":{"anthropic":{"models":{"claude-sonnet-4-5":{"context_window":200000,"price_input_per_mtok":2.5,"price_output_per_mtok":10}}}}}`
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	mc := cfg.Providers["anthropic"].Models["claude-sonnet-4-5"]
	if mc.PriceInputPerMTok != 2.5 || mc.PriceOutputPerMTok != 10 {
		t.Errorf("parsed price = %v/%v, want 2.5/10", mc.PriceInputPerMTok, mc.PriceOutputPerMTok)
	}
}

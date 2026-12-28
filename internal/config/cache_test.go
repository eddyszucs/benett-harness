package config

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCacheConfigFieldsParseFromConfiguration checks the JSON keys
// cache_control, cache_ttl and the cache prices decode into the config.
func TestCacheConfigFieldsParseFromConfiguration(t *testing.T) {
	var cfg Config
	body := `{"providers":{"anthropic":{"cache_control":false,"models":{"claude-sonnet-4-6":{` +
		`"cache_ttl":"1h","price_cache_read_per_mtok":0.3,"price_cache_write_per_mtok":3.75}}}}}`
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	pc := cfg.Providers["anthropic"]
	if pc.CacheControl == nil || *pc.CacheControl != false {
		t.Errorf("cache_control = %v, want false", pc.CacheControl)
	}
	mc := pc.Models["claude-sonnet-4-6"]
	if mc.CacheTTL != "1h" {
		t.Errorf("cache_ttl = %q, want 1h", mc.CacheTTL)
	}
	if mc.PriceCacheReadPerMTok != 0.3 || mc.PriceCacheWritePerMTok != 3.75 {
		t.Errorf("cache prices = %v/%v, want 0.3/3.75",
			mc.PriceCacheReadPerMTok, mc.PriceCacheWritePerMTok)
	}
}

// TestCacheSettingsMerge checks that a layer that omits a cache setting
// inherits the lower layer and a layer that sets one wins.
func TestCacheSettingsMerge(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }
	baseConfig := func() ProviderConfig {
		return ProviderConfig{
			CacheControl: boolPtr(false),
			Models: map[string]ModelConfig{
				"m": {
					ContextWindow:          1000,
					PriceInputPerMTok:      3,
					PriceOutputPerMTok:     15,
					PriceCacheReadPerMTok:  0.3,
					PriceCacheWritePerMTok: 3.75,
					CacheTTL:               "1h",
				},
			},
		}
	}

	t.Run("an empty overlay inherits every cache setting", func(t *testing.T) {
		got := baseConfig().mergeProvider(ProviderConfig{
			Models: map[string]ModelConfig{"m": {ContextWindow: 2000}},
		})
		if got.CacheControl == nil || *got.CacheControl != false {
			t.Errorf("cache_control = %v, want false kept", got.CacheControl)
		}
		mc := got.Models["m"]
		if mc.PriceCacheReadPerMTok != 0.3 || mc.PriceCacheWritePerMTok != 3.75 {
			t.Errorf("cache prices = %v/%v, want 0.3/3.75 kept",
				mc.PriceCacheReadPerMTok, mc.PriceCacheWritePerMTok)
		}
		if mc.CacheTTL != "1h" {
			t.Errorf("cache_ttl = %q, want 1h kept", mc.CacheTTL)
		}
	})

	t.Run("an overlay price and ttl win", func(t *testing.T) {
		got := baseConfig().mergeProvider(ProviderConfig{
			CacheControl: boolPtr(true),
			Models: map[string]ModelConfig{
				"m": {
					PriceCacheReadPerMTok:  0.1,
					PriceCacheWritePerMTok: 1.25,
					CacheTTL:               "5m",
				},
			},
		})
		if got.CacheControl == nil || *got.CacheControl != true {
			t.Errorf("cache_control = %v, want true", got.CacheControl)
		}
		mc := got.Models["m"]
		if mc.PriceCacheReadPerMTok != 0.1 || mc.PriceCacheWritePerMTok != 1.25 {
			t.Errorf("cache prices = %v/%v, want 0.1/1.25",
				mc.PriceCacheReadPerMTok, mc.PriceCacheWritePerMTok)
		}
		if mc.CacheTTL != "5m" {
			t.Errorf("cache_ttl = %q, want 5m", mc.CacheTTL)
		}
		if mc.PriceInputPerMTok != 3 || mc.PriceOutputPerMTok != 15 {
			t.Errorf("base prices = %v/%v, want 3/15 kept",
				mc.PriceInputPerMTok, mc.PriceOutputPerMTok)
		}
	})

	t.Run("a non-positive cache price inherits the lower layer", func(t *testing.T) {
		got := baseConfig().mergeProvider(ProviderConfig{
			Models: map[string]ModelConfig{
				"m": {PriceCacheReadPerMTok: -1, PriceCacheWritePerMTok: 0},
			},
		})
		mc := got.Models["m"]
		if mc.PriceCacheReadPerMTok != 0.3 || mc.PriceCacheWritePerMTok != 3.75 {
			t.Errorf("cache prices = %v/%v, want 0.3/3.75 kept",
				mc.PriceCacheReadPerMTok, mc.PriceCacheWritePerMTok)
		}
	})

	t.Run("the base value is not modified through the result", func(t *testing.T) {
		base := baseConfig()
		got := base.mergeProvider(ProviderConfig{CacheControl: boolPtr(true)})
		if got.CacheControl == nil || *got.CacheControl != true {
			t.Fatalf("cache_control = %v, want true", got.CacheControl)
		}
		if *base.CacheControl != false {
			t.Error("the base cache_control was changed through the merge")
		}
	})
}

// TestCacheSettingsSurviveLoadLayers checks that a user layer and a project
// layer merge cache settings per field on the final configuration.
func TestCacheSettingsSurviveLoadLayers(t *testing.T) {
	paths := effortTestPaths(t)
	writeUserConfig(t, paths, `{"providers":{"anthropic":{"cache_control":false,"models":{"claude-sonnet-4-6":{`+
		`"context_window":200000,"cache_ttl":"1h","price_cache_read_per_mtok":0.3,"price_cache_write_per_mtok":3.75}}}}}`)
	writeProjectConfig(t, paths, `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{`+
		`"context_window":210000,"cache_ttl":" 5M "}}}}}`)

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	pc := cfg.Providers["anthropic"]
	if pc.CacheControl == nil || *pc.CacheControl != false {
		t.Errorf("cache_control = %v, want false inherited from the user layer", pc.CacheControl)
	}
	mc := pc.Models["claude-sonnet-4-6"]
	if mc.ContextWindow != 210000 {
		t.Errorf("context window = %d, want 210000 from the project", mc.ContextWindow)
	}
	if mc.CacheTTL != "5m" {
		t.Errorf("cache_ttl = %q, want 5m normalized from the project", mc.CacheTTL)
	}
	if mc.PriceCacheReadPerMTok != 0.3 || mc.PriceCacheWritePerMTok != 3.75 {
		t.Errorf("cache prices = %v/%v, want 0.3/3.75 inherited from the user layer",
			mc.PriceCacheReadPerMTok, mc.PriceCacheWritePerMTok)
	}
}

// TestProjectCacheControlOnlyOverlayMerges checks that a project layer
// carrying only cache_control for an existing provider is not dropped
// as a hollow entry: the higher layer that sets it wins. A project-only
// provider whose only setting is cache_control counts as a setting and
// is inserted; one with nothing at all is still skipped.
func TestProjectCacheControlOnlyOverlayMerges(t *testing.T) {
	off := false
	base := Default()
	project := Config{
		Providers: map[string]ProviderConfig{
			"minimax":    {CacheControl: &off},
			"cacheonly":  {CacheControl: &off},
			"completely": {},
		},
	}

	got := base.merge(project, projectScope)

	if cc := got.Providers["minimax"].CacheControl; cc == nil || *cc != false {
		t.Errorf("minimax cache_control = %v, want false from the project overlay", cc)
	}
	if cc := got.Providers["cacheonly"].CacheControl; cc == nil || *cc != false {
		t.Errorf("cacheonly cache_control = %v, want false inserted", cc)
	}
	if _, ok := got.Providers["completely"]; ok {
		t.Errorf("the empty project provider completely was inserted")
	}
}

// TestCacheTTLForResolvesCapabilityCandidates checks that the TTL lookup
// walks the same candidate keys as the capability override, including a
// slash-bearing model id declared under the provider-qualified key.
func TestCacheTTLForResolvesCapabilityCandidates(t *testing.T) {
	newCfg := func() Config {
		cfg := Default()
		cfg.Providers["gateway"] = ProviderConfig{
			Models: map[string]ModelConfig{
				"gateway/vendor/model": {CacheTTL: "1h"},
				"m":                    {CacheTTL: " 1H "},
			},
		}
		return cfg
	}

	tests := []struct {
		name     string
		provider string
		model    string
		want     string
	}{
		{
			name:     "a slash-bearing model resolves its qualified declaration",
			provider: "gateway",
			model:    "vendor/model",
			want:     "1h",
		},
		{
			name:     "a qualified model resolves its qualified declaration",
			provider: "gateway",
			model:    "gateway/vendor/model",
			want:     "1h",
		},
		{
			name:     "a bare model resolves the provider-qualified key first",
			provider: "gateway",
			model:    "m",
			want:     "1h",
		},
		{
			name:     "an undeclared provider has no TTL",
			provider: "nope",
			model:    "m",
			want:     "",
		},
		{
			name:     "a model without a declaration has no TTL",
			provider: "gateway",
			model:    "other",
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := newCfg().CacheTTLFor(tt.provider, tt.model); got != tt.want {
				t.Errorf("CacheTTLFor(%q, %q) = %q, want %q", tt.provider, tt.model, got, tt.want)
			}
		})
	}
}

// TestCacheTTLNormalizeOnLoad checks that a valid cache lifetime is trimmed
// and lower-cased and that an unknown one fails the load loudly.
func TestCacheTTLNormalizeOnLoad(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{raw: `""`, want: ""},
		{raw: `"5m"`, want: "5m"},
		{raw: `" 1H "`, want: "1h"},
		{raw: `"5M"`, want: "5m"},
		{raw: `"  "`, want: ""},
	}
	for _, tt := range valid {
		t.Run("valid "+tt.raw, func(t *testing.T) {
			paths := effortTestPaths(t)
			writeUserConfig(t, paths, `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{`+
				`"cache_ttl":`+tt.raw+`}}}}}`)
			cfg, err := Load(paths)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.Providers["anthropic"].Models["claude-sonnet-4-6"].CacheTTL; got != tt.want {
				t.Errorf("cache_ttl = %q, want %q", got, tt.want)
			}
		})
	}

	invalid := []string{"2h", "1m", "forever"}
	for _, raw := range invalid {
		t.Run("invalid "+raw, func(t *testing.T) {
			paths := effortTestPaths(t)
			writeUserConfig(t, paths, `{"providers":{"anthropic":{"models":{"claude-sonnet-4-6":{`+
				`"cache_ttl":"`+raw+`"}}}}}`)
			_, err := Load(paths)
			if err == nil {
				t.Fatalf("Load accepted cache_ttl %q, want an error", raw)
			}
			for _, want := range []string{"cache_ttl", raw} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}

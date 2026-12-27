package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestBuildProviderClientWiresCacheConfig checks that the provider and model
// cache settings of the configuration reach the wire: enabled by default,
// extended TTL with its beta header for cache_ttl 1h, and no cache_control
// or beta header at all when cache_control is false.
func TestBuildProviderClientWiresCacheConfig(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }
	tests := []struct {
		name         string
		cacheControl *bool
		cacheTTL     string
		wantMarked   bool
		wantTTL      bool
		wantBeta     string
	}{
		{
			name:       "the default enables the breakpoints on the five-minute cache",
			wantMarked: true,
		},
		{
			name:       "cache_ttl 1h adds the ttl and the beta header",
			cacheTTL:   "1h",
			wantMarked: true,
			wantTTL:    true,
			wantBeta:   "extended-cache-ttl-2025-04-11",
		},
		{
			name:         "cache_control false removes every cache_control and the beta header",
			cacheControl: boolPtr(false),
			cacheTTL:     "1h",
			wantMarked:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotBody []byte
			var gotBeta string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotBody, _ = io.ReadAll(r.Body)
				gotBeta = r.Header.Get("anthropic-beta")
				w.Header().Set("content-type", "application/json")
				fmt.Fprint(w, `{"model":"m","content":[],"stop_reason":"end_turn","usage":{}}`)
			}))
			defer srv.Close()

			cfg := config.Default()
			pc := config.ProviderConfig{
				APIType:      config.APITypeAnthropic,
				BaseURL:      srv.URL,
				Auth:         config.AuthNone,
				CacheControl: tt.cacheControl,
				Models: map[string]config.ModelConfig{
					"m": {CacheTTL: tt.cacheTTL},
				},
			}
			cfg.Providers["gateway"] = pc

			client, err := buildProviderClient(cfg, "gateway", pc)
			if err != nil {
				t.Fatalf("buildProviderClient: %v", err)
			}
			_, err = client.Complete(context.Background(), provider.Request{
				Model:        "gateway/m",
				SystemBlocks: []provider.SystemBlock{{Text: "the rules", Cacheable: true}},
				Messages: []provider.Message{{
					Role:    provider.RoleUser,
					Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}},
				}},
			})
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}

			var body map[string]any
			if err := json.Unmarshal(gotBody, &body); err != nil {
				t.Fatalf("decode body: %v\n%s", err, gotBody)
			}
			raw := string(gotBody)
			if marked := strings.Contains(raw, "cache_control"); marked != tt.wantMarked {
				t.Errorf("body carries cache_control = %v, want %v\n%s", marked, tt.wantMarked, raw)
			}
			if withTTL := strings.Contains(raw, `"ttl":"1h"`); withTTL != tt.wantTTL {
				t.Errorf("body carries ttl 1h = %v, want %v\n%s", withTTL, tt.wantTTL, raw)
			}
			if gotBeta != tt.wantBeta {
				t.Errorf("anthropic-beta = %q, want %q", gotBeta, tt.wantBeta)
			}
		})
	}
}

// TestBuildProviderClientResolvesSlashBearingCacheTTL checks that a model id
// that itself contains a slash resolves the cache_ttl declared under the
// provider-qualified key (gateway/vendor/model), the same candidate walk the
// config helper uses.
func TestBuildProviderClientResolvesSlashBearingCacheTTL(t *testing.T) {
	var gotBody []byte
	var gotBeta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		gotBeta = r.Header.Get("anthropic-beta")
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"m","content":[],"stop_reason":"end_turn","usage":{}}`)
	}))
	defer srv.Close()

	cfg := config.Default()
	pc := config.ProviderConfig{
		APIType: config.APITypeAnthropic,
		BaseURL: srv.URL,
		Auth:    config.AuthNone,
		Models: map[string]config.ModelConfig{
			"gateway/vendor/model": {CacheTTL: "1h"},
		},
	}
	cfg.Providers["gateway"] = pc

	client, err := buildProviderClient(cfg, "gateway", pc)
	if err != nil {
		t.Fatalf("buildProviderClient: %v", err)
	}
	if _, err := client.Complete(context.Background(), provider.Request{
		Model:    "vendor/model",
		Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if !strings.Contains(string(gotBody), `"ttl":"1h"`) {
		t.Errorf("body does not carry the one-hour ttl: %s", gotBody)
	}
	if gotBeta != "extended-cache-ttl-2025-04-11" {
		t.Errorf("anthropic-beta = %q, want the extended cache TTL header", gotBeta)
	}
}

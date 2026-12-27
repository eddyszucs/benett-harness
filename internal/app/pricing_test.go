package app

import (
	"context"
	"math"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestPriceFor(t *testing.T) {
	t.Run("the config price wins over the catalog", func(t *testing.T) {
		cfg := config.Default()
		pc := cfg.Providers["anthropic"]
		pc.Models = map[string]config.ModelConfig{
			"claude-sonnet-4-5": {ContextWindow: 200000, PriceInputPerMTok: 10, PriceOutputPerMTok: 50},
		}
		cfg.Providers["anthropic"] = pc

		in, out, ok := PriceFor(cfg, "anthropic/claude-sonnet-4-5")
		if !ok || in != 10 || out != 50 {
			t.Fatalf("PriceFor = %v/%v, %v; want 10/50, true", in, out, ok)
		}
	})

	t.Run("a config price on a model absent from the catalog wins", func(t *testing.T) {
		cfg := config.Default()
		cfg.Providers["minimax"].Models["MiniMax-M9"] = config.ModelConfig{
			ContextWindow:      1000000,
			PriceInputPerMTok:  1,
			PriceOutputPerMTok: 5,
		}

		in, out, ok := PriceFor(cfg, "minimax/MiniMax-M9")
		if !ok || in != 1 || out != 5 {
			t.Fatalf("PriceFor = %v/%v, %v; want 1/5, true", in, out, ok)
		}
	})

	t.Run("the catalog is the fallback", func(t *testing.T) {
		cfg := config.Default()
		// Snapshot: anthropic/claude-sonnet-4-6 carries the published price
		// 3/15; the deprecated claude-sonnet-4-5 must stay absent.
		in, out, ok := PriceFor(cfg, "anthropic/claude-sonnet-4-6")
		if !ok || in != 3 || out != 15 {
			t.Fatalf("PriceFor = %v/%v, %v; want 3/15, true", in, out, ok)
		}
		if in, out, ok := PriceFor(cfg, "anthropic/claude-sonnet-4-5"); ok || in != 0 || out != 0 {
			t.Fatalf("deprecated qualified sonnet PriceFor = %v/%v, %v; want 0/0, false", in, out, ok)
		}
	})

	t.Run("a model with no price anywhere is unpriced", func(t *testing.T) {
		cfg := config.Default()
		// Snapshot: gemini/gemma-4-26b-a4b-it has no price fields
		// (price_input_per_mtok omitted => 0 means unknown).
		if in, out, ok := PriceFor(cfg, "gemini/gemma-4-26b-a4b-it"); ok || in != 0 || out != 0 {
			t.Fatalf("PriceFor = %v/%v, %v; want 0/0, false", in, out, ok)
		}
		if _, _, ok := PriceFor(cfg, "nope/model"); ok {
			t.Fatal("an unknown model was priced")
		}
		if _, _, ok := PriceFor(cfg, ""); ok {
			t.Fatal("an empty model was priced")
		}
	})
}

func TestCostForUsageBillsCacheAtTheInputRate(t *testing.T) {
	got := costForUsage(1_000_000, 500_000, 3, 15)
	want := 3.0 + 7.5
	if math.Abs(got-want) > 1e-12 {
		t.Errorf("costForUsage = %v, want %v", got, want)
	}
}

func TestCachePriceFor(t *testing.T) {
	t.Run("a bare declaration resolves from the qualified model", func(t *testing.T) {
		cfg := config.Default()
		cfg.Providers["anthropic"].Models["claude-sonnet-4-6"] = config.ModelConfig{
			PriceCacheReadPerMTok:  0.3,
			PriceCacheWritePerMTok: 3.75,
		}
		read, write := CachePriceFor(cfg, "anthropic/claude-sonnet-4-6")
		if read != 0.3 || write != 3.75 {
			t.Fatalf("CachePriceFor = %v/%v, want 0.3/3.75", read, write)
		}
	})

	t.Run("a qualified declaration wins over the bare one", func(t *testing.T) {
		cfg := config.Default()
		cfg.Providers["anthropic"].Models["claude-sonnet-4-6"] = config.ModelConfig{
			PriceCacheReadPerMTok: 0.3,
		}
		cfg.Providers["anthropic"].Models["anthropic/claude-sonnet-4-6"] = config.ModelConfig{
			PriceCacheReadPerMTok: 0.1,
		}
		read, write := CachePriceFor(cfg, "anthropic/claude-sonnet-4-6")
		if read != 0.1 || write != 0 {
			t.Fatalf("CachePriceFor = %v/%v, want 0.1/0", read, write)
		}
	})

	t.Run("an unset or unknown model has no cache prices", func(t *testing.T) {
		cfg := config.Default()
		if read, write := CachePriceFor(cfg, "anthropic/claude-sonnet-4-6"); read != 0 || write != 0 {
			t.Errorf("CachePriceFor = %v/%v, want 0/0", read, write)
		}
		if read, write := CachePriceFor(cfg, ""); read != 0 || write != 0 {
			t.Errorf("CachePriceFor of empty model = %v/%v, want 0/0", read, write)
		}
	})
}

func TestCostForUsageSplit(t *testing.T) {
	tests := []struct {
		name       string
		uncached   int
		cacheRead  int
		cacheWrite int
		output     int
		in, out    float64
		read, wr   float64
		want       float64
	}{
		{
			name:       "explicit cache prices bill every share at its own rate",
			uncached:   1_000_000,
			cacheRead:  2_000_000,
			cacheWrite: 1_000_000,
			output:     500_000,
			in:         3,
			out:        15,
			read:       0.3,
			wr:         3.75,
			want:       3 + 0.6 + 3.75 + 7.5,
		},
		{
			name:       "unset cache prices fall back to the input rate",
			uncached:   1_000_000,
			cacheRead:  2_000_000,
			cacheWrite: 1_000_000,
			output:     500_000,
			in:         3,
			out:        15,
			want:       4*3 + 0.5*15,
		},
		{
			name:       "a set read price with an unset write price falls back per field",
			uncached:   1_000_000,
			cacheRead:  2_000_000,
			cacheWrite: 1_000_000,
			output:     500_000,
			in:         3,
			out:        15,
			read:       0.3,
			want:       3 + 0.6 + 3 + 7.5,
		},
		{
			name:       "a negative rate is treated as unset",
			uncached:   1_000_000,
			cacheRead:  2_000_000,
			cacheWrite: 1_000_000,
			output:     500_000,
			in:         3,
			out:        15,
			read:       -1,
			wr:         -1,
			want:       4*3 + 0.5*15,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := costForUsageSplit(tt.uncached, tt.cacheRead, tt.cacheWrite, tt.output,
				tt.in, tt.out, tt.read, tt.wr)
			if math.Abs(got-tt.want) > 1e-12 {
				t.Errorf("costForUsageSplit = %v, want %v", got, tt.want)
			}
		})
	}
}

// cacheSplitFakeProvider reports a usage with uncached input, cache reads and
// cache writes.
type cacheSplitFakeProvider struct{}

func (p *cacheSplitFakeProvider) Name() string { return "fake" }

func (p *cacheSplitFakeProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	return &provider.Response{
		Model:      "m",
		Content:    []provider.Content{{Type: provider.BlockText, Text: "ok"}},
		StopReason: "end_turn",
		Usage: provider.Usage{
			InputTokens:         100,
			OutputTokens:        10,
			CacheReadTokens:     900,
			CacheCreationTokens: 50,
		},
	}, nil
}

func (p *cacheSplitFakeProvider) ContextWindow(string) int { return 1000 }

func TestSessionCostAndUsageSplitCachePrices(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["fake"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models: map[string]config.ModelConfig{
			"m": {
				PriceInputPerMTok:      3,
				PriceOutputPerMTok:     15,
				PriceCacheReadPerMTok:  0.3,
				PriceCacheWritePerMTok: 3.75,
			},
		},
	}

	loop := agent.New(agent.Options{
		Provider:     &cacheSplitFakeProvider{},
		Model:        "m",
		ProviderName: "fake",
	})
	loop.SetModel("m")
	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	sess := &Session{Loop: loop, Config: cfg}

	wantCost := (100*3 + 900*0.3 + 50*3.75 + 10*15) / 1_000_000.0
	cost, priced := sess.Cost()
	if !priced {
		t.Fatal("Cost reported unpriced for a priced model")
	}
	if math.Abs(cost-wantCost) > 1e-12 {
		t.Errorf("Cost = %v, want %v", cost, wantCost)
	}

	rows := sess.SessionUsage()
	if len(rows) != 1 {
		t.Fatalf("SessionUsage returned %d rows, want 1", len(rows))
	}
	row := rows[0]
	if row.Input != 1050 || row.Output != 10 || row.CacheRead != 900 || row.CacheCreation != 50 {
		t.Errorf("row = %+v, want input 1050 output 10 cache read 900 creation 50", row)
	}
	if !row.Priced || math.Abs(row.CostUSD-wantCost) > 1e-12 {
		t.Errorf("row cost = %v priced %v, want %v true", row.CostUSD, row.Priced, wantCost)
	}
}

func TestCostForCallUsage(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["fake"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models: map[string]config.ModelConfig{
			"m": {
				PriceInputPerMTok:      3,
				PriceOutputPerMTok:     15,
				PriceCacheReadPerMTok:  0.3,
				PriceCacheWritePerMTok: 3.75,
			},
		},
	}

	t.Run("unmeasured usage is not priced", func(t *testing.T) {
		if _, ok := costForCallUsage(cfg, "fake/m", provider.Usage{Unmeasured: true}); ok {
			t.Error("an unmeasured usage was priced")
		}
	})

	t.Run("an unpriced model is not priced", func(t *testing.T) {
		if _, ok := costForCallUsage(cfg, "fake/unknown", provider.Usage{InputTokens: 1}); ok {
			t.Error("an unpriced model was priced")
		}
	})

	t.Run("a priced model splits the cache shares", func(t *testing.T) {
		usage := provider.Usage{
			InputTokens:         100,
			OutputTokens:        10,
			CacheReadTokens:     900,
			CacheCreationTokens: 50,
		}
		got, ok := costForCallUsage(cfg, "fake/m", usage)
		if !ok {
			t.Fatal("a priced model reported unpriced")
		}
		want := (100*3 + 900*0.3 + 50*3.75 + 10*15) / 1_000_000.0
		if math.Abs(got-want) > 1e-12 {
			t.Errorf("cost = %v, want %v", got, want)
		}
	})
}

// TestSubagentCacheUsageIsBilledAtCacheRates checks that a subagent's cache
// counters reach the parent's per-model accounting with the split intact and
// that Session.Cost bills the cache reads and writes at their declared rates.
func TestSubagentCacheUsageIsBilledAtCacheRates(t *testing.T) {
	prov := &stubProvider{response: &provider.Response{
		Model:   "stub/model",
		Content: []provider.Content{{Type: provider.BlockText, Text: "the review"}},
		Usage: provider.Usage{
			InputTokens:         100,
			OutputTokens:        10,
			CacheReadTokens:     900,
			CacheCreationTokens: 50,
		},
	}}
	agents := agentTestRegistry(t, "reviewer",
		"---\nname: reviewer\ndescription: Reviews code\n---\n\nYou review code.\n")
	sess := agentTestSession(t, prov, agents)
	cfg := config.Default()
	cfg.Providers["stub"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models: map[string]config.ModelConfig{
			"model": {
				PriceInputPerMTok:      3,
				PriceOutputPerMTok:     15,
				PriceCacheReadPerMTok:  0.3,
				PriceCacheWritePerMTok: 3.75,
			},
		},
	}
	sess.Config = cfg

	if _, err := sess.Loop.RunAgent(context.Background(), "reviewer", "review the code"); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}

	usage := sess.Loop.UsageByModel()["stub/model"]
	if usage.InputTokens != 100 || usage.CacheReadTokens != 900 || usage.CacheCreationTokens != 50 ||
		usage.OutputTokens != 10 || usage.TotalInputTokens() != 1050 {
		t.Fatalf("parent UsageByModel[stub/model] = %+v (total input %d), want uncached 100 cache read 900 creation 50 output 10 total 1050",
			usage, usage.TotalInputTokens())
	}
	want := (100*3 + 900*0.3 + 50*3.75 + 10*15) / 1_000_000.0
	cost, priced := sess.Cost()
	if !priced {
		t.Fatal("Cost reported unpriced for a priced subagent model")
	}
	if math.Abs(cost-want) > 1e-12 {
		t.Errorf("Cost = %v, want %v billed at the split cache rates", cost, want)
	}
}

func TestFormatUSD(t *testing.T) {
	tests := []struct {
		amount float64
		want   string
	}{
		{amount: 0, want: "$0"},
		{amount: -1, want: "$0"},
		{amount: 0.0001, want: "$0.0001"},
		{amount: 0.0042, want: "$0.0042"},
		{amount: 0.005, want: "$0.005"},
		{amount: 0.0099, want: "$0.0099"},
		{amount: 0.01, want: "$0.01"},
		{amount: 1.234, want: "$1.23"},
		{amount: 12.5, want: "$12.50"},
	}
	for _, tt := range tests {
		if got := formatUSD(tt.amount); got != tt.want {
			t.Errorf("formatUSD(%v) = %q, want %q", tt.amount, got, tt.want)
		}
	}
}

// usageFakeProvider reports one fixed usage per call.
type usageFakeProvider struct{}

func (p *usageFakeProvider) Name() string { return "fake" }

func (p *usageFakeProvider) Complete(context.Context, provider.Request) (*provider.Response, error) {
	return &provider.Response{
		Model:      "m",
		Content:    []provider.Content{{Type: provider.BlockText, Text: "ok"}},
		StopReason: "end_turn",
		Usage: provider.Usage{
			InputTokens:     100,
			OutputTokens:    10,
			CacheReadTokens: 900,
		},
	}, nil
}

func (p *usageFakeProvider) ContextWindow(string) int { return 1000 }

func TestSessionCostAndUsageUseTotalInput(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["fake"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models: map[string]config.ModelConfig{
			"m": {PriceInputPerMTok: 3, PriceOutputPerMTok: 15},
		},
	}

	loop := agent.New(agent.Options{
		Provider:     &usageFakeProvider{},
		Model:        "m",
		ProviderName: "fake",
	})
	loop.SetModel("m")
	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	sess := &Session{Loop: loop, Config: cfg}

	// Total input is 1000 (100 uncached + 900 cache read), output 10.
	wantCost := (1000*3 + 10*15) / 1_000_000.0
	cost, priced := sess.Cost()
	if !priced {
		t.Fatal("Cost reported unpriced for a priced model")
	}
	if math.Abs(cost-wantCost) > 1e-12 {
		t.Errorf("Cost = %v, want %v", cost, wantCost)
	}

	rows := sess.SessionUsage()
	if len(rows) != 1 {
		t.Fatalf("SessionUsage returned %d rows, want 1", len(rows))
	}
	row := rows[0]
	if row.Model != "fake/m" {
		t.Errorf("row model = %q, want fake/m", row.Model)
	}
	if row.Input != 1000 || row.Output != 10 || row.CacheRead != 900 {
		t.Errorf("row = %+v, want input 1000 output 10 cache read 900", row)
	}
	if !row.Priced || math.Abs(row.CostUSD-wantCost) > 1e-12 {
		t.Errorf("row cost = %v priced %v, want %v true", row.CostUSD, row.Priced, wantCost)
	}
}

func TestSessionCostIsUnpricedWhenAModelHasNoPrice(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["fake"] = config.ProviderConfig{
		APIType: config.APITypeOpenAI,
		Models: map[string]config.ModelConfig{
			"m": {PriceInputPerMTok: 3, PriceOutputPerMTok: 15},
		},
	}

	loop := agent.New(agent.Options{
		Provider:     &usageFakeProvider{},
		Model:        "m",
		ProviderName: "fake",
	})
	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, _, err := loop.SetModel("unpriced"); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if _, err := loop.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	sess := &Session{Loop: loop, Config: cfg}
	if _, priced := sess.Cost(); priced {
		t.Error("Cost reported a complete total although one model is unpriced")
	}

	rows := sess.SessionUsage()
	if len(rows) != 2 {
		t.Fatalf("SessionUsage returned %d rows, want 2", len(rows))
	}
	byModel := map[string]bool{}
	for _, row := range rows {
		byModel[row.Model] = row.Priced
	}
	if !byModel["fake/m"] {
		t.Error("the priced model is marked unpriced")
	}
	if byModel["fake/unpriced"] {
		t.Error("the unpriced model is marked priced")
	}
}

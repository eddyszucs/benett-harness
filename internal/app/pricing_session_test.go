package app

import (
	"context"
	"math"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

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

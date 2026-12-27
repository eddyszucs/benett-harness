package cli

import (
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// PriceFor returns the price of a model in US dollars per million input and
// output tokens.
//
// A price pair declared in the configuration of the user always wins over
// the embedded catalog, whose prices are reference values only. A pair is
// declared when its input price is positive. A model that is neither
// declared nor in the catalog with a published price is unpriced: ok is
// false and the caller must not show a zero as if it were free.
func PriceFor(cfg config.Config, qualifiedModel string) (inPerMTok, outPerMTok float64, ok bool) {
	qualifiedModel = strings.TrimSpace(qualifiedModel)
	if qualifiedModel == "" {
		return 0, 0, false
	}

	if pc, bare, err := cfg.ResolveProvider(qualifiedModel); err == nil {
		for _, name := range []string{qualifiedModel, bare} {
			if mc, declared := pc.Models[name]; declared && mc.PriceInputPerMTok > 0 {
				return mc.PriceInputPerMTok, mc.PriceOutputPerMTok, true
			}
		}
	}

	if in, out, found := provider.CatalogPrice("", qualifiedModel); found && in > 0 {
		return in, out, true
	}
	return 0, 0, false
}

// CachePriceFor returns the optional cache prices of a model in US dollars
// per million cache-read and cache-write tokens.
//
// Cache prices are declared in the configuration only (the embedded catalog
// carries no cache rates). Each field is resolved independently across the
// qualified and bare model declarations, like PriceFor; zero means unset and
// the caller falls back to the input rate. The write price is a single rate
// and does not distinguish the five-minute and one-hour TTLs.
func CachePriceFor(cfg config.Config, qualifiedModel string) (readPerMTok, writePerMTok float64) {
	qualifiedModel = strings.TrimSpace(qualifiedModel)
	if qualifiedModel == "" {
		return 0, 0
	}

	if pc, bare, err := cfg.ResolveProvider(qualifiedModel); err == nil {
		for _, name := range []string{qualifiedModel, bare} {
			mc, declared := pc.Models[name]
			if !declared {
				continue
			}
			if readPerMTok == 0 && mc.PriceCacheReadPerMTok > 0 {
				readPerMTok = mc.PriceCacheReadPerMTok
			}
			if writePerMTok == 0 && mc.PriceCacheWritePerMTok > 0 {
				writePerMTok = mc.PriceCacheWritePerMTok
			}
		}
	}
	return readPerMTok, writePerMTok
}

// costForUsage returns the estimated cost of one usage in US dollars when
// only the total input is known:
//
// cost = totalInputTokens × inPrice + outputTokens × outPrice
//
// It is the total-input approximation of the pre-split estimate; callers
// with a cache split use costForUsageSplit.
func costForUsage(totalInputTokens, outputTokens int, inPerMTok, outPerMTok float64) float64 {
	return (float64(totalInputTokens)*inPerMTok + float64(outputTokens)*outPerMTok) / 1_000_000
}

// costForUsageSplit returns the estimated cost of one usage in US dollars
// with the cache split apart.
//
// Uncached input is billed at the input rate, output at the output rate,
// cache reads at the cache-read rate and cache writes at the cache-write
// rate. A cache rate that is zero (unset) falls back to the input rate, so
// a model without declared cache prices keeps the historical total-input
// estimate. The write rate is TTL-agnostic: the configuration has one
// cache-write price for both the five-minute and the one-hour cache.
func costForUsageSplit(uncached, cacheRead, cacheWrite, outputTokens int, inPerMTok, outPerMTok, cacheReadPerMTok, cacheWritePerMTok float64) float64 {
	if cacheReadPerMTok <= 0 {
		cacheReadPerMTok = inPerMTok
	}
	if cacheWritePerMTok <= 0 {
		cacheWritePerMTok = inPerMTok
	}
	return (float64(uncached)*inPerMTok +
		float64(cacheRead)*cacheReadPerMTok +
		float64(cacheWrite)*cacheWritePerMTok +
		float64(outputTokens)*outPerMTok) / 1_000_000
}

// CostForModelUsage returns the estimated cost of one runtime usage record
// for a model and whether the model is priced. The runtime Usage keeps the
// uncached input apart from the cache counters, so the split is exact.
func CostForModelUsage(cfg config.Config, model string, usage provider.Usage) (float64, bool) {
	inPrice, outPrice, ok := PriceFor(cfg, model)
	if !ok {
		return 0, false
	}
	readPrice, writePrice := CachePriceFor(cfg, model)
	return costForUsageSplit(usage.InputTokens, usage.CacheReadTokens, usage.CacheCreationTokens,
		usage.OutputTokens, inPrice, outPrice, readPrice, writePrice), true
}

// CostForCallUsage returns the estimated cost of one call's usage for a
// model and whether it is priced. An unmeasured usage is not priced: there
// is no token count to bill.
func CostForCallUsage(cfg config.Config, model string, usage provider.Usage) (float64, bool) {
	if usage.Unmeasured {
		return 0, false
	}
	return CostForModelUsage(cfg, model, usage)
}

// formatUSD renders a dollar amount: below one cent four decimals with
// trailing zeros trimmed, otherwise two decimals.
func formatUSD(amount float64) string {
	if amount < 0 {
		amount = 0
	}
	if amount < 0.01 {
		text := strings.TrimRight(fmt.Sprintf("%.4f", amount), "0")
		text = strings.TrimRight(text, ".")
		if text == "" {
			text = "0"
		}
		return "$" + text
	}
	return fmt.Sprintf("$%.2f", amount)
}

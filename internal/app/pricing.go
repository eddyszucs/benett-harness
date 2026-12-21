package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tui"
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

// costForUsage returns the estimated cost of one usage in US dollars.
//
// cost = totalInputTokens × inPrice + outputTokens × outPrice
//
// The total input includes the cache reads and the cache writes, so every
// input token is billed at the input rate. The runtime provider.Usage keeps
// the cache split apart and TotalInputTokens sums it; a transcript stores the
// total directly.
func costForUsage(totalInputTokens, outputTokens int, inPerMTok, outPerMTok float64) float64 {
	return (float64(totalInputTokens)*inPerMTok + float64(outputTokens)*outPerMTok) / 1_000_000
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

// Cost returns the estimated cost of the session in US dollars and whether
// the total is complete: priced is false when the session spent no tokens or
// when any model that spent tokens has no known price.
func (s *Session) Cost() (usd float64, priced bool) {
	if s == nil || s.Loop == nil {
		return 0, false
	}

	byModel := s.Loop.UsageByModel()
	if len(byModel) == 0 {
		return 0, false
	}

	for model, usage := range byModel {
		input := usage.TotalInputTokens()
		if input == 0 && usage.OutputTokens == 0 {
			continue
		}
		inPrice, outPrice, ok := PriceFor(s.Config, model)
		if !ok {
			return 0, false
		}
		usd += costForUsage(input, usage.OutputTokens, inPrice, outPrice)
	}
	if usd == 0 && !anyTokens(byModel) {
		return 0, false
	}
	return usd, true
}

// anyTokens reports whether any row of a usage map spent tokens.
func anyTokens(byModel map[string]provider.Usage) bool {
	for _, usage := range byModel {
		if usage.TotalInputTokens() > 0 || usage.OutputTokens > 0 {
			return true
		}
	}
	return false
}

// SessionUsage returns the per-model usage and estimated cost of the session
// for the /usage modal, sorted by model.
func (s *Session) SessionUsage() []tui.ModelUsageView {
	if s == nil || s.Loop == nil {
		return nil
	}

	byModel := s.Loop.UsageByModel()
	names := make([]string, 0, len(byModel))
	for model := range byModel {
		names = append(names, model)
	}
	sort.Strings(names)

	views := make([]tui.ModelUsageView, 0, len(names))
	for _, model := range names {
		usage := byModel[model]
		view := tui.ModelUsageView{
			Model:         model,
			Input:         usage.TotalInputTokens(),
			Output:        usage.OutputTokens,
			CacheRead:     usage.CacheReadTokens,
			CacheCreation: usage.CacheCreationTokens,
		}
		if inPrice, outPrice, ok := PriceFor(s.Config, model); ok {
			view.Priced = true
			view.CostUSD = costForUsage(view.Input, view.Output, inPrice, outPrice)
		}
		views = append(views, view)
	}
	return views
}

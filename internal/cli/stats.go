// The stats command: a shareable report of usage and estimated cost over
// time.
//
// The report is shareable by design, so it carries the bare project name and
// never a path: the working directory is shown only as its base name when the
// report is filtered to the current project, and the JSON carries no project
// at all.

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// statsModelJSON is one model row of the JSON report. A nil CostUSD means the
// model has no known price; zero is a real price.
type statsModelJSON struct {
	Model               string   `json:"model"`
	InputTokens         int      `json:"input_tokens"`
	OutputTokens        int      `json:"output_tokens"`
	CacheReadTokens     int      `json:"cache_read_tokens"`
	CacheCreationTokens int      `json:"cache_creation_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
}

// statsTotalJSON is the total row of the JSON report.
type statsTotalJSON struct {
	InputTokens         int      `json:"input_tokens"`
	OutputTokens        int      `json:"output_tokens"`
	CacheReadTokens     int      `json:"cache_read_tokens"`
	CacheCreationTokens int      `json:"cache_creation_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
}

// statsReport is the JSON output of the stats command.
type statsReport struct {
	Days           int              `json:"days"`
	Models         []statsModelJSON `json:"models"`
	Total          statsTotalJSON   `json:"total"`
	UnpricedModels []string         `json:"unpriced_models"`
}

// RunStats writes the usage report of the store.
//
// days bounds the events to the last N days; zero (or less) means all time.
// jsonOut writes the machine-readable report. thisProject keeps only the
// sessions of workDir, and the text header then names the project by its base
// name only.
//
// The prices declared in the configuration always win over the embedded
// catalog. An unpriced model is reported as such and listed in the total, not
// counted as zero cost.
func RunStats(out io.Writer, workDir string, days int, jsonOut, thisProject bool) error {
	if days < 0 {
		return fmt.Errorf("--days must be zero or more")
	}

	paths, err := config.ResolvePaths(workDir)
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	store := session.NewStore(paths.SessionsDir())

	var since time.Time
	if days > 0 {
		since = time.Now().AddDate(0, 0, -days)
	}
	filterDir := ""
	if thisProject {
		filterDir = paths.WorkDir
	}

	models, dayTotals, total, err := store.UsageTotals(since, filterDir)
	if err != nil {
		return err
	}

	// The configuration is read for the declared prices only. A broken
	// configuration must not hide the usage: the catalog prices still
	// apply, and /doctor is the place that reports the broken file.
	cfg, cfgErr := config.LoadWithProfile(paths, "")
	if cfgErr != nil {
		cfg = config.Default()
	}

	rows := make([]statsModelJSON, 0, len(models))
	unpriced := make([]string, 0)
	var pricedTotal float64
	pricedCount := 0
	for _, model := range models {
		row := statsModelJSON{
			Model:               model.Model,
			InputTokens:         model.Input,
			OutputTokens:        model.Output,
			CacheReadTokens:     model.CacheRead,
			CacheCreationTokens: model.CacheCreation,
		}
		if inPrice, outPrice, ok := PriceFor(cfg, model.Model); ok {
			// The stored input is the total input including the cached
			// shares; the uncached share is what is billed at the input
			// rate.
			uncached := model.Input - model.CacheRead - model.CacheCreation
			if uncached < 0 {
				uncached = 0
			}
			readPrice, writePrice := CachePriceFor(cfg, model.Model)
			cost := costForUsageSplit(uncached, model.CacheRead, model.CacheCreation,
				model.Output, inPrice, outPrice, readPrice, writePrice)
			row.CostUSD = &cost
			pricedTotal += cost
			pricedCount++
		} else {
			unpriced = append(unpriced, model.Model)
		}
		rows = append(rows, row)
	}

	if jsonOut {
		report := statsReport{
			Days:           days,
			Models:         rows,
			UnpricedModels: unpriced,
			Total: statsTotalJSON{
				InputTokens:         total.Input,
				OutputTokens:        total.Output,
				CacheReadTokens:     total.CacheRead,
				CacheCreationTokens: total.CacheCreation,
			},
		}
		if len(unpriced) == 0 && pricedCount > 0 {
			cost := pricedTotal
			report.Total.CostUSD = &cost
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return fmt.Errorf("write the stats as JSON: %w", err)
		}
		return nil
	}

	header := "benett stats — all time"
	if days > 0 {
		header = fmt.Sprintf("benett stats — last %d days", days)
	}
	if thisProject {
		header += " · project: " + filepath.Base(paths.WorkDir)
	}
	if _, err := fmt.Fprintln(out, header); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}

	if len(rows) == 0 {
		if _, err := fmt.Fprintln(out, "no usage recorded"); err != nil {
			return err
		}
	} else {
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintln(w, "MODEL\tIN\tOUT\tEST"); err != nil {
			return err
		}
		for _, row := range rows {
			est := "unpriced"
			if row.CostUSD != nil {
				est = provider.FormatUSD(*row.CostUSD)
			}
			if _, err := fmt.Fprintf(w, "%s\t%d\t%d\t%s\n",
				singleLine(row.Model), row.InputTokens, row.OutputTokens, est); err != nil {
				return err
			}
		}
		if err := w.Flush(); err != nil {
			return fmt.Errorf("write the stats: %w", err)
		}
	}

	recentDays := dayTotals
	if len(recentDays) > 7 {
		recentDays = recentDays[len(recentDays)-7:]
	}
	if len(recentDays) > 0 {
		if _, err := fmt.Fprintln(out); err != nil {
			return err
		}
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintln(w, "DAY\tIN\tOUT"); err != nil {
			return err
		}
		for _, day := range recentDays {
			if _, err := fmt.Fprintf(w, "%s\t%d\t%d\n", day.Day, day.Input, day.Output); err != nil {
				return err
			}
		}
		if err := w.Flush(); err != nil {
			return fmt.Errorf("write the stats: %w", err)
		}
	}

	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	costText := "unpriced"
	if pricedCount > 0 {
		costText = provider.FormatUSD(pricedTotal)
	}
	if len(unpriced) > 0 {
		costText += fmt.Sprintf(" (+ unpriced: %s)", strings.Join(unpriced, ", "))
	}
	_, err = fmt.Fprintf(out, "total: %d in · %d out · %s\n", total.Input, total.Output, costText)
	return err
}

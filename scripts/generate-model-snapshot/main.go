// Command generate-model-snapshot builds internal/provider/models_snapshot.json
// from the public models.dev catalog (https://models.dev/api.json).
//
// Run it from the repository root:
//
//	go run ./scripts/generate-model-snapshot
//
// The command is a development tool, never called by benett at runtime:
// sessions read the committed snapshot offline. The output is deterministic
// (sorted by provider and model, levels in canonical effort order, no
// timestamps), so re-running it against an unchanged upstream catalog
// produces a byte-identical file.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	sourceURL = "https://models.dev/api.json"
	// models.dev answers 403 without a User-Agent header.
	userAgent = "benett-harness-model-snapshot/1.0"
	outPath   = "internal/provider/models_snapshot.json"
)

// providerMapping is the only hardcoded model of the generator: the
// models.dev provider id on the left, the benett routing name on the right.
// The table is explicit so an upstream provider rename fails loudly (the
// source provider is missing) instead of silently dropping a whole family.
var providerMapping = []struct {
	Source   string
	Provider string
}{
	{Source: "anthropic", Provider: "anthropic"},
	{Source: "openai", Provider: "openai"},
	{Source: "google", Provider: "gemini"},
	{Source: "deepseek", Provider: "deepseek"},
	{Source: "xai", Provider: "xai"},
	{Source: "zai", Provider: "zai"},
	{Source: "alibaba", Provider: "qwen"},
	{Source: "moonshotai", Provider: "moonshot"},
	{Source: "minimax", Provider: "minimax"},
	{Source: "openrouter", Provider: "openrouter"},
}

// openrouterSource is the source id whose entries are mirrors of the
// native providers and are deduplicated against them.
const openrouterSource = "openrouter"

// effortOrder is the canonical effort vocabulary. Levels outside it are
// dropped: the harness never invents a level a provider did not report.
var effortOrder = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

type apiProvider struct {
	Models map[string]apiModel `json:"models"`
}

type apiModel struct {
	ID               string         `json:"id"`
	Status           string         `json:"status"`
	CanonicalModelID string         `json:"canonical_model_id"`
	Reasoning        bool           `json:"reasoning"`
	Type             string         `json:"type"`
	ToolCall         bool           `json:"tool_call"`
	Modalities       *apiModalities `json:"modalities"`
	Limit            apiLimit       `json:"limit"`
	Cost             *apiCost       `json:"cost"`
	ReasoningOptions []apiReasonOpt `json:"reasoning_options"`
}

type apiModalities struct {
	Input  []string `json:"input"`
	Output []string `json:"output"`
}

type apiLimit struct {
	Context int `json:"context"`
	Input   int `json:"input"`
	Output  int `json:"output"`
}

type apiCost struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

type apiReasonOpt struct {
	Type   string   `json:"type"`
	Values []string `json:"values"`
}

// snapshotModel matches provider.CatalogModel's JSON encoding. It is
// duplicated on purpose: the generator must compile before the snapshot
// exists, and the generator itself is stdlib-only.
type snapshotModel struct {
	Provider           string   `json:"provider"`
	Model              string   `json:"model"`
	ContextWindow      int      `json:"context_window,omitempty"`
	PriceInputPerMTok  float64  `json:"price_input_per_mtok,omitempty"`
	PriceOutputPerMTok float64  `json:"price_output_per_mtok,omitempty"`
	OutputTokens       int      `json:"output_tokens,omitempty"`
	InputTokens        int      `json:"input_tokens,omitempty"`
	ReasoningKind      string   `json:"reasoning_kind,omitempty"`
	EffortLevels       []string `json:"effort_levels,omitempty"`
	DefaultEffort      string   `json:"default_effort,omitempty"`
	CanonicalModelID   string   `json:"canonical_model_id,omitempty"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "generate-model-snapshot:", err)
		os.Exit(1)
	}
}

func run() error {
	data, err := fetch()
	if err != nil {
		return err
	}

	catalog, stats, err := build(data)
	if err != nil {
		return err
	}

	out, err := json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		return fmt.Errorf("encode snapshot: %w", err)
	}
	out = append(out, '\n')

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(outPath, out, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}

	fmt.Printf("wrote %s: %d models (%d deprecated excluded, %d non-chat filtered, %d openrouter mirrors dropped)\n",
		outPath, len(catalog), stats.deprecated, stats.filtered, stats.deduped)
	return nil
}

func fetch() ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, sourceURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", sourceURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("fetch %s: unexpected status %d: %s",
			sourceURL, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", sourceURL, err)
	}
	return data, nil
}

type buildStats struct {
	deprecated int
	filtered   int
	deduped    int
}

func build(data []byte) ([]snapshotModel, buildStats, error) {
	var api map[string]apiProvider
	if err := json.Unmarshal(data, &api); err != nil {
		return nil, buildStats{}, fmt.Errorf("decode %s: %w", sourceURL, err)
	}

	var stats buildStats
	catalog := make([]snapshotModel, 0, 512)
	nativeKeys := make(map[string]struct{})

	// Native providers first so the OpenRouter mirrors can be matched
	// against the canonical key of every native chat model.
	for _, mapping := range providerMapping {
		if mapping.Source == openrouterSource {
			continue
		}
		provider, ok := api[mapping.Source]
		if !ok {
			return nil, buildStats{}, fmt.Errorf("provider %q is missing from %s", mapping.Source, sourceURL)
		}
		models := sortedModelIDs(provider.Models)
		for _, id := range models {
			m := provider.Models[id]
			if !keepModel(m, &stats) {
				continue
			}
			catalog = append(catalog, toSnapshotModel(mapping.Provider, id, m))
			nativeKeys[canonicalKey(mapping.Source, id, m)] = struct{}{}
		}
	}

	// OpenRouter mirrors the native models under vendor-prefixed ids. When
	// its canonical candidate names a native model that is in the snapshot,
	// the native entry wins and the mirror is dropped.
	openrouter, ok := api[openrouterSource]
	if !ok {
		return nil, buildStats{}, fmt.Errorf("provider %q is missing from %s", openrouterSource, sourceURL)
	}
	for _, id := range sortedModelIDs(openrouter.Models) {
		m := openrouter.Models[id]
		if !keepModel(m, &stats) {
			continue
		}
		if _, mirrored := nativeKeys[canonicalKey(openrouterSource, id, m)]; mirrored {
			stats.deduped++
			continue
		}
		catalog = append(catalog, toSnapshotModel("openrouter", id, m))
	}

	sort.Slice(catalog, func(i, j int) bool {
		if catalog[i].Provider != catalog[j].Provider {
			return catalog[i].Provider < catalog[j].Provider
		}
		return catalog[i].Model < catalog[j].Model
	})
	return catalog, stats, nil
}

func sortedModelIDs(models map[string]apiModel) []string {
	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// keepModel applies the snapshot filter before deduplication.
//
// A model is kept when it is not deprecated and looks like a chat/coding
// model:
//   - a non-empty `type` other than "chat" marks a non-chat model
//     (embedding, image, speech, transcription, realtime, video) and is
//     excluded;
//   - a model whose declared output modalities do not include "text" is a
//     generation/audio model and is excluded;
//   - a model that declares a non-text output modality (audio, image, ...)
//     AND does not support tool calling is a generation endpoint, not a
//     chat/coding model, and is excluded. Text+image reasoning/research
//     models and multimodal chat models that do support tools are kept.
//     This removes the music/audio-only lyria entries without a name list;
//   - missing modality metadata is kept, so an older chat entry without it
//     is not dropped.
//
// tool_call is not required for a text-only model: some chat models of
// OpenRouter and the Perplexity family do not expose tool calling, and
// dropping them would hide mainstream chat models from the picker.
func keepModel(m apiModel, stats *buildStats) bool {
	if m.Status == "deprecated" {
		stats.deprecated++
		return false
	}
	if m.Type != "" && m.Type != "chat" {
		stats.filtered++
		return false
	}
	if m.Modalities != nil && len(m.Modalities.Output) > 0 {
		hasText := false
		hasNonText := false
		for _, modality := range m.Modalities.Output {
			if modality == "text" {
				hasText = true
				continue
			}
			hasNonText = true
		}
		if !hasText {
			stats.filtered++
			return false
		}
		if hasNonText && !m.ToolCall {
			stats.filtered++
			return false
		}
	}
	return true
}

// canonicalKey is the deduplication key of a model.
//
// It is canonical_model_id when the source provides one. Otherwise an
// OpenRouter entry (whose id is already vendor-prefixed, e.g.
// "anthropic/claude-sonnet-4-5") uses its own id, and a native entry uses
// "<models.dev source>/<id>" (e.g. "anthropic/claude-sonnet-4-6"). That
// makes the two shapes comparable without mapping vendor spellings.
func canonicalKey(sourceID, id string, m apiModel) string {
	if canonical := strings.TrimSpace(m.CanonicalModelID); canonical != "" {
		return canonical
	}
	if sourceID == openrouterSource {
		return id
	}
	return sourceID + "/" + id
}

func toSnapshotModel(providerName, id string, m apiModel) snapshotModel {
	entry := snapshotModel{
		Provider:         providerName,
		Model:            id,
		ContextWindow:    m.Limit.Context,
		InputTokens:      m.Limit.Input,
		OutputTokens:     m.Limit.Output,
		CanonicalModelID: strings.TrimSpace(m.CanonicalModelID),
	}
	// Cost is nil when the source publishes no price; a free entry
	// publishes {"input":0,"output":0}. Both map to zero in the snapshot:
	// zero therefore means unknown-or-free, and the reader treats it as
	// unpriced. No separate free flag is invented here.
	if m.Cost != nil {
		entry.PriceInputPerMTok = m.Cost.Input
		entry.PriceOutputPerMTok = m.Cost.Output
	}
	entry.ReasoningKind, entry.EffortLevels = reasoning(m)
	return entry
}

// reasoning maps the reasoning options of a model to the harness'
// ReasoningKind and its supported effort levels.
//
// Kind priority: budget_tokens > effort > toggle > none. When a model has
// both budget_tokens and effort (Claude often carries toggle + effort +
// budget), the kind is "budget" and the effort levels of the effort option
// are still recorded: the picker and the clamp keep working on the levels,
// and the wire layer decides how to express one for a budget model.
//
// A model with reasoning == true and no reasoning_options is "toggle", not
// "none": reasoning is present but exposes no controllable effort levels.
// "none" would be dishonest and would suppress the legacy family heuristic
// for reasoning-capable models such as deepseek-r1 or grok-4.20-reasoning;
// toggle is the honest middle, and the wire layer sends nothing for a
// toggle record except its Anthropic/Z.ai cases. reasoning == false (or
// absent) with no options is "none" with no levels.
func reasoning(m apiModel) (kind string, levels []string) {
	if len(m.ReasoningOptions) == 0 {
		if m.Reasoning {
			return "toggle", nil
		}
		return "none", nil
	}
	hasBudget, hasEffort, hasToggle := false, false, false
	var values []string
	for _, opt := range m.ReasoningOptions {
		switch opt.Type {
		case "budget_tokens":
			hasBudget = true
		case "effort":
			hasEffort = true
			values = append(values, opt.Values...)
		case "toggle":
			hasToggle = true
		}
	}
	switch {
	case hasBudget:
		kind = "budget"
	case hasEffort:
		kind = "effort"
	case hasToggle:
		kind = "toggle"
	default:
		if m.Reasoning {
			return "toggle", nil
		}
		return "none", nil
	}
	return kind, canonicalLevels(values)
}

// canonicalLevels lowercases, trims, filters and deduplicates levels and
// returns them in canonical effort order. Unknown values are dropped.
func canonicalLevels(values []string) []string {
	seen := make(map[string]bool, len(values))
	for _, raw := range values {
		value := strings.ToLower(strings.TrimSpace(raw))
		for _, known := range effortOrder {
			if value == known {
				seen[value] = true
				break
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	levels := make([]string, 0, len(seen))
	for _, known := range effortOrder {
		if seen[known] {
			levels = append(levels, known)
		}
	}
	return levels
}

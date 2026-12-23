package provider

import "strings"

// CatalogProvider describes one provider of the embedded catalog.
//
// The catalog is deliberately small and lives in the binary: the harness
// never fetches a model database over the network, so a session works
// offline. Every entry is one this repository already documents, and the
// configuration of the user always wins over the catalog.
type CatalogProvider struct {
	// Name is the routing name of the provider.
	Name string
	// Label is the human-readable name shown in the picker.
	Label string
	// BaseURL is the default API root.
	BaseURL string
	// APIType is the wire format: "anthropic" or "openai".
	APIType string
	// KeyEnv is the environment variable that holds the API key.
	KeyEnv string
	// Auth selects whether the provider requires an API key: empty means
	// required, "none" is an unauthenticated local endpoint (Ollama). It
	// mirrors config.ProviderConfig.Auth.
	Auth string
}

// CatalogProviders is the embedded provider catalog.
//
// Later providers enter the configuration through /connect like openai:
// openai and the providers below are catalog-only, while anthropic,
// minimax and openrouter are the long-standing backends of
// config.Default().
var CatalogProviders = []CatalogProvider{
	{Name: "anthropic", Label: "Anthropic", BaseURL: "https://api.anthropic.com", APIType: "anthropic", KeyEnv: "ANTHROPIC_API_KEY"},
	{Name: "minimax", Label: "MiniMax", BaseURL: "https://api.minimax.io/anthropic", APIType: "anthropic", KeyEnv: "MINIMAX_API_KEY"},
	{Name: "openai", Label: "OpenAI", BaseURL: "https://api.openai.com/v1", APIType: "openai", KeyEnv: "OPENAI_API_KEY"},
	{Name: "openrouter", Label: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", APIType: "openai", KeyEnv: "OPENROUTER_API_KEY"},
	{Name: "gemini", Label: "Google Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", APIType: "openai", KeyEnv: "GEMINI_API_KEY"},
	{Name: "deepseek", Label: "DeepSeek", BaseURL: "https://api.deepseek.com", APIType: "openai", KeyEnv: "DEEPSEEK_API_KEY"},
	// Current canonical host per the xAI API reference; api.x.ai/v1 is
	// legacy-documented and remains a config override.
	{Name: "xai", Label: "xAI", BaseURL: "https://api.grok.com/v1", APIType: "openai", KeyEnv: "XAI_API_KEY"},
	// Anthropic format chosen: Z.ai officially verifies this endpoint for
	// Claude-Code-shaped agents. ZAI_API_KEY is the name in their API
	// introduction; no other official env name is published.
	{Name: "zai", Label: "Z.ai (GLM)", BaseURL: "https://api.z.ai/api/anthropic", APIType: "anthropic", KeyEnv: "ZAI_API_KEY"},
	{Name: "qwen", Label: "Qwen (Alibaba)", BaseURL: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", APIType: "openai", KeyEnv: "DASHSCOPE_API_KEY"},
	{Name: "moonshot", Label: "Moonshot (Kimi)", BaseURL: "https://api.moonshot.ai/anthropic", APIType: "anthropic", KeyEnv: "MOONSHOT_API_KEY"},
	{Name: "ollama", Label: "Ollama (local)", BaseURL: "http://localhost:11434/v1", APIType: "openai", KeyEnv: "", Auth: "none"},
}

// CatalogProviderByName returns the catalog entry of a provider.
func CatalogProviderByName(name string) (CatalogProvider, bool) {
	for _, provider := range CatalogProviders {
		if provider.Name == name {
			return provider, true
		}
	}
	return CatalogProvider{}, false
}

// IsCatalogProvider reports whether a name is a provider of the catalog.
func IsCatalogProvider(name string) bool {
	_, ok := CatalogProviderByName(name)
	return ok
}

// CatalogModel is one model of the embedded catalog with the context
// window this repository can vouch for.
//
// The entries are curated by hand and not fetched from a model database: a
// wrong context-window number feeds straight into compaction decisions, so
// an entry is added only with a reliable source. A window declared in the
// configuration of the user always wins over these values.
type CatalogModel struct {
	// Provider is the routing name of the provider that serves the model.
	Provider string
	// Model is the model id as the provider names it.
	Model string
	// ContextWindow is the model's context size in tokens.
	ContextWindow int
	// PriceInputPerMTok is the published list price of one million input
	// tokens in US dollars. Zero means the price is unknown.
	//
	// The prices are reference values only: they are the published list
	// prices of the provider when the entry was written, and they go
	// stale. Verify them before relying on them for a budget. A price
	// declared in the configuration of the user always wins over these.
	PriceInputPerMTok float64
	// PriceOutputPerMTok is the published list price of one million
	// output tokens in US dollars. Zero means the price is unknown.
	PriceOutputPerMTok float64
}

// CatalogModels is the embedded model catalog.
var CatalogModels = []CatalogModel{
	{Provider: "anthropic", Model: "claude-sonnet-4-5", ContextWindow: 200_000, PriceInputPerMTok: 3, PriceOutputPerMTok: 15},
	{Provider: "anthropic", Model: "claude-opus-4-1", ContextWindow: 200_000, PriceInputPerMTok: 15, PriceOutputPerMTok: 75},
	{Provider: "anthropic", Model: "claude-haiku-4-5", ContextWindow: 200_000, PriceInputPerMTok: 1, PriceOutputPerMTok: 5},
	// The MiniMax prices are left at zero: they are not reliably
	// published, and zero means unknown. Declare them in the
	// configuration to price a MiniMax session.
	{Provider: "minimax", Model: "MiniMax-M3", ContextWindow: 1_000_000},
	{Provider: "minimax", Model: "MiniMax-M3.1-Flash", ContextWindow: 1_000_000},
	{Provider: "gemini", Model: "gemini-4-carbon", ContextWindow: 1_000_000, PriceInputPerMTok: 4, PriceOutputPerMTok: 20},
	{Provider: "gemini", Model: "gemini-4-neon", ContextWindow: 1_000_000, PriceInputPerMTok: 3, PriceOutputPerMTok: 15},
	{Provider: "gemini", Model: "gemini-helium", ContextWindow: 1_000_000, PriceInputPerMTok: 1.5, PriceOutputPerMTok: 7.5},
	{Provider: "gemini", Model: "gemini-4-hydrogen", ContextWindow: 1_000_000, PriceInputPerMTok: 1.5, PriceOutputPerMTok: 7.5},
	// Intro price through 2026-12-31; $1.5/$7.5 from 2027-01-01.
	{Provider: "gemini", Model: "gemini-3.8-flash", ContextWindow: 1_048_576, PriceInputPerMTok: 0.75, PriceOutputPerMTok: 3.75},
	{Provider: "deepseek", Model: "deepseek-flash", ContextWindow: 1_000_000, PriceInputPerMTok: 0.15, PriceOutputPerMTok: 0.60},
	// Off-peak cache-miss prices; peak is double — reference only.
	{Provider: "deepseek", Model: "deepseek-v4-pro", ContextWindow: 1_000_000, PriceInputPerMTok: 0.66, PriceOutputPerMTok: 1.98},
	{Provider: "xai", Model: "grok-4.7", ContextWindow: 500_000, PriceInputPerMTok: 2, PriceOutputPerMTok: 6},
	{Provider: "xai", Model: "grok-4.6", ContextWindow: 500_000, PriceInputPerMTok: 2, PriceOutputPerMTok: 6},
	{Provider: "xai", Model: "grok-4.5", ContextWindow: 500_000, PriceInputPerMTok: 2, PriceOutputPerMTok: 6},
	// Short-context tier; the long-context tier doubles — reference only.
	{Provider: "xai", Model: "grok-4.3", ContextWindow: 1_000_000, PriceInputPerMTok: 1.25, PriceOutputPerMTok: 2.50},
	{Provider: "zai", Model: "glm-5.4", ContextWindow: 1_000_000, PriceInputPerMTok: 1.4, PriceOutputPerMTok: 4.4},
	{Provider: "zai", Model: "glm-5.3", ContextWindow: 1_000_000, PriceInputPerMTok: 1.4, PriceOutputPerMTok: 4.4},
	{Provider: "zai", Model: "glm-5.3-flash", ContextWindow: 1_000_000, PriceInputPerMTok: 0.15, PriceOutputPerMTok: 0.50},
	{Provider: "zai", Model: "glm-5.2", ContextWindow: 1_000_000, PriceInputPerMTok: 1.4, PriceOutputPerMTok: 4.4},
	// Model Studio publishes these prices in CNY, not USD, so the price
	// stays zero (unknown) per the catalog rule.
	{Provider: "qwen", Model: "qwen4-max", ContextWindow: 1_000_000},
	{Provider: "qwen", Model: "qwen3.8-flash", ContextWindow: 1_000_000},
	{Provider: "qwen", Model: "qwen3.7-plus", ContextWindow: 1_000_000},
	{Provider: "moonshot", Model: "kimi-k3.1-pro", ContextWindow: 1_048_576, PriceInputPerMTok: 2, PriceOutputPerMTok: 10},
	{Provider: "moonshot", Model: "kimi-k3.1-pro-highspeed", ContextWindow: 1_048_576, PriceInputPerMTok: 4, PriceOutputPerMTok: 20},
	{Provider: "moonshot", Model: "kimi-k3", ContextWindow: 1_048_576, PriceInputPerMTok: 3, PriceOutputPerMTok: 15},
	// No Ollama entries: local tags are the user's, installed models differ
	// per machine and have no published context window or price.
}

// CatalogWindow returns the catalog context window of a model.
//
// The model may be qualified ("anthropic/claude-sonnet-4-5") or bare. A
// qualified model names its own provider; a bare one is matched against
// provider when it is not empty, and against the whole catalog otherwise.
func CatalogWindow(providerName, model string) (int, bool) {
	if qualifiedProvider, qualifiedModel, ok := strings.Cut(model, "/"); ok {
		providerName = qualifiedProvider
		model = qualifiedModel
	}
	for _, entry := range CatalogModels {
		if entry.Model != model {
			continue
		}
		if providerName != "" && entry.Provider != providerName {
			continue
		}
		return entry.ContextWindow, true
	}
	return 0, false
}

// CatalogPrice returns the catalog price of a model, in US dollars per
// million input and output tokens.
//
// The model may be qualified ("anthropic/claude-sonnet-4-5") or bare, with
// the same matching rule as CatalogWindow. ok is false when the model is not
// in the catalog or its price is unknown (zero input price).
//
// The values are reference-only: the configuration of the user always wins.
func CatalogPrice(providerName, model string) (inPerMTok, outPerMTok float64, ok bool) {
	if qualifiedProvider, qualifiedModel, cut := strings.Cut(model, "/"); cut {
		providerName = qualifiedProvider
		model = qualifiedModel
	}
	for _, entry := range CatalogModels {
		if entry.Model != model {
			continue
		}
		if providerName != "" && entry.Provider != providerName {
			continue
		}
		if entry.PriceInputPerMTok <= 0 {
			return 0, 0, false
		}
		return entry.PriceInputPerMTok, entry.PriceOutputPerMTok, true
	}
	return 0, 0, false
}

// baseModelName returns the model id without a namespace prefix, in lower
// case, for the family checks.
func baseModelName(model string) string {
	if idx := strings.LastIndex(model, "/"); idx >= 0 {
		model = model[idx+1:]
	}
	return strings.ToLower(strings.TrimSpace(model))
}

// IsClaudeModel reports whether a model id belongs to the Claude family,
// the Anthropic models that accept a thinking budget.
func IsClaudeModel(model string) bool {
	return strings.HasPrefix(baseModelName(model), "claude")
}

// IsReasoningModel reports whether a model id belongs to the OpenAI
// reasoning family that accepts a reasoning_effort field: o1/o3/o4 style
// names and the gpt-5 family.
func IsReasoningModel(model string) bool {
	base := baseModelName(model)
	if strings.HasPrefix(base, "gpt-5") {
		return true
	}
	if len(base) >= 2 && base[0] == 'o' && base[1] >= '1' && base[1] <= '9' {
		return true
	}
	return false
}

// IsGeminiModel reports whether a model id belongs to the Gemini family.
func IsGeminiModel(model string) bool {
	return strings.HasPrefix(baseModelName(model), "gemini-")
}

// IsDeepSeekModel reports whether a model id belongs to the DeepSeek family.
func IsDeepSeekModel(model string) bool {
	return strings.HasPrefix(baseModelName(model), "deepseek-")
}

// IsGrokModel reports whether a model id belongs to the Grok family.
func IsGrokModel(model string) bool {
	return strings.HasPrefix(baseModelName(model), "grok-")
}

// IsGLMModel reports whether a model id belongs to the GLM family.
func IsGLMModel(model string) bool {
	return strings.HasPrefix(baseModelName(model), "glm-")
}

// IsQwenModel reports whether a model id belongs to the Qwen family. A local
// Ollama tag such as "qwen3:8b" also matches; SupportsEffortFor handles that
// with the provider.
func IsQwenModel(model string) bool {
	return strings.HasPrefix(baseModelName(model), "qwen")
}

// IsKimiModel reports whether a model id belongs to the Kimi family.
func IsKimiModel(model string) bool {
	return strings.HasPrefix(baseModelName(model), "kimi-")
}

// SupportsEffortFor reports whether the harness can send a reasoning effort
// for a model of a provider. It is provider-aware because model names collide
// across providers (an Ollama tag "qwen3:8b" is not the Qwen API); an
// unknown or empty provider falls back to the model family rule.
func SupportsEffortFor(providerName, model string) bool {
	switch providerName {
	case "ollama":
		// Local models carry model-defined effort values; never sent blindly.
		return false
	case "gemini":
		return IsGeminiModel(model)
	case "deepseek":
		return IsDeepSeekModel(model)
	case "xai":
		return IsGrokModel(model)
	case "zai":
		return IsGLMModel(model)
	case "qwen":
		return IsQwenModel(model)
	case "moonshot":
		return IsKimiModel(model)
	default:
		return IsClaudeModel(model) || IsReasoningModel(model) || IsGeminiModel(model) || IsDeepSeekModel(model) || IsGrokModel(model) || IsGLMModel(model) || IsQwenModel(model) || IsKimiModel(model)
	}
}

// SupportsEffort reports whether the harness can send a reasoning effort
// for a model family when the provider is unknown: Claude, the OpenAI
// reasoning family, and now Gemini, DeepSeek, Grok, GLM, Qwen and Kimi.
// A model outside these families keeps the setting but receives nothing.
func SupportsEffort(model string) bool {
	return SupportsEffortFor("", model)
}

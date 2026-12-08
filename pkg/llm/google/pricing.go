package google

import (
	"sort"
	"strings"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// defaultContextWindow is the shared input and output token budget of current
// Gemini models. It keeps auto-compaction active for models without built-in
// pricing.
const defaultContextWindow = 1_048_576

// builtinPricing lists verified per-token list prices. Other models can still
// be used; their cost is reported as zero unless google.pricing configures it.
var builtinPricing = map[string]llmtypes.ModelPricing{
	"gemini-4-neon": {
		// List price at release (November 2026); Neon has no free tier.
		Input:         0.000003,   // $3.00 per million tokens
		CachedInput:   0.00000015, // $0.15 per million tokens
		Output:        0.000015,   // $15.00 per million tokens, including thinking
		ContextWindow: defaultContextWindow,
	},
}

// BuiltinModels returns the model IDs with built-in pricing.
func BuiltinModels() []string {
	models := make([]string, 0, len(builtinPricing))
	for model := range builtinPricing {
		models = append(models, model)
	}
	sort.Strings(models)
	return models
}

// ConfiguredPricingModels returns model IDs with custom pricing.
func ConfiguredPricingModels(config llmtypes.Config) []string {
	pricing := googleConfig(config).Pricing
	models := make([]string, 0, len(pricing))
	for model := range pricing {
		if model = strings.TrimSpace(model); model != "" {
			models = append(models, model)
		}
	}
	sort.Strings(models)
	return models
}

// modelPricing returns custom pricing first, then built-in pricing. Unknown
// models cost nothing but keep the default context window.
func modelPricing(config llmtypes.Config, model string) llmtypes.ModelPricing {
	pricing, ok := googleConfig(config).Pricing[model]
	if !ok {
		pricing, ok = builtinPricing[model]
	}
	if !ok {
		pricing = llmtypes.ModelPricing{}
	}
	if pricing.ContextWindow <= 0 {
		pricing.ContextWindow = defaultContextWindow
	}
	return pricing
}

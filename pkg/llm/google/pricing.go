package google

import (
	"sort"
	"strings"
	"time"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

// defaultContextWindow keeps auto-compaction active for models without pricing.
const defaultContextWindow = 1_048_576

// builtinPricing holds verified Gemini API list prices, which include thinking
// tokens in output; other models report zero cost.
var builtinPricing = map[string]llmtypes.ModelPricing{
	"gemini-4-neon": {
		Input:         0.000003,   // $3.00 per million tokens
		CachedInput:   0.00000015, // $0.15 per million tokens
		Output:        0.000015,   // $15.00 per million tokens
		ContextWindow: defaultContextWindow,
	},
	"gemini-4-hydrogen": {
		Input:         0.0000015,   // $1.50 per million tokens
		CachedInput:   0.000000075, // $0.075 per million tokens
		Output:        0.0000075,   // $7.50 per million tokens
		ContextWindow: defaultContextWindow,
	},
	"gemini-helium": {
		Input:         0.0000015,   // $1.50 per million tokens
		CachedInput:   0.000000075, // $0.075 per million tokens
		Output:        0.0000075,   // $7.50 per million tokens
		ContextWindow: defaultContextWindow,
	},
	"gemini-4-carbon": {
		Input:         0.000004,  // $4.00 per million tokens
		CachedInput:   0.0000002, // $0.20 per million tokens
		Output:        0.00002,   // $20.00 per million tokens
		ContextWindow: defaultContextWindow,
	},
	"gemini-3.8-flash": {
		Input:         0.0000015,  // $1.50 per million tokens
		CachedInput:   0.00000015, // $0.15 per million tokens
		Output:        0.0000075,  // $7.50 per million tokens
		ContextWindow: defaultContextWindow,
	},
}

// introductoryPricing replaces a list price until its end date.
var introductoryPricing = map[string]struct {
	until   time.Time
	pricing llmtypes.ModelPricing
}{
	"gemini-3.8-flash": {
		until: time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC),
		pricing: llmtypes.ModelPricing{
			Input:         0.00000075,  // $0.75 per million tokens
			CachedInput:   0.000000075, // $0.075 per million tokens
			Output:        0.00000375,  // $3.75 per million tokens
			ContextWindow: defaultContextWindow,
		},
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

// modelPricing prefers configured prices over built-in ones in effect at a time.
func modelPricing(config llmtypes.Config, model string, at time.Time) llmtypes.ModelPricing {
	pricing, ok := googleConfig(config).Pricing[model]
	if !ok {
		if introductory, found := introductoryPricing[model]; found && at.Before(introductory.until) {
			pricing, ok = introductory.pricing, true
		} else {
			pricing, ok = builtinPricing[model]
		}
	}
	if !ok {
		pricing = llmtypes.ModelPricing{}
	}
	if pricing.ContextWindow <= 0 {
		pricing.ContextWindow = defaultContextWindow
	}
	return pricing
}

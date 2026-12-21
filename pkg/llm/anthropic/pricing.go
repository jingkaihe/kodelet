package anthropic

import (
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
)

const (
	// These model IDs are not yet defined in anthropic-sdk-go v1.84.0.
	modelClaudeOpus56   anthropic.Model = "claude-opus-5-6"
	modelClaudeSonnet56 anthropic.Model = "claude-sonnet-5-6"
	modelClaudeFable52  anthropic.Model = "claude-fable-5-2"
	modelClaudeMythos52 anthropic.Model = "claude-mythos-5-2"

	modelClaudeMythosPreview   anthropic.Model = "claude-mythos-preview"
	modelClaude35Haiku         anthropic.Model = "claude-3-5-haiku"
	modelClaude35Haiku20241022 anthropic.Model = "claude-3-5-haiku-20241022"
	// Retain supported Sonnet 4.5 IDs despite SDK constant deprecation.
	modelClaudeSonnet45         anthropic.Model = "claude-sonnet-4-5"
	modelClaudeSonnet4520250929 anthropic.Model = "claude-sonnet-4-5-20250929"
)

// ModelPricing holds the per-token pricing for different operations
type ModelPricing struct {
	Input                float64
	Output               float64
	PromptCachingWrite5m float64
	PromptCachingWrite1h float64
	PromptCachingRead    float64
	ContextWindow        int
}

// ModelPricingMap maps model names to their pricing information
var ModelPricingMap = map[anthropic.Model]ModelPricing{
	modelClaudeOpus56: {
		// https://platform.claude.com/docs/en/models/opus-5-6/overview
		Input:                0.000004,  // $4.00 per million tokens
		Output:               0.000020,  // $20.00 per million tokens
		PromptCachingWrite5m: 0.000005,  // $5.00 per million tokens
		PromptCachingWrite1h: 0.000008,  // $8.00 per million tokens
		PromptCachingRead:    0.0000002, // $0.20 per million tokens
		ContextWindow:        1_000_000,
	},
	modelClaudeSonnet56: {
		// https://platform.claude.com/docs/en/models/sonnet-5-6/overview
		Input:                0.000002,  // $2.00 per million tokens
		Output:               0.000010,  // $10.00 per million tokens
		PromptCachingWrite5m: 0.0000025, // $2.50 per million tokens
		PromptCachingWrite1h: 0.000004,  // $4.00 per million tokens
		PromptCachingRead:    0.0000001, // $0.10 per million tokens
		ContextWindow:        1_000_000,
	},
	modelClaudeFable52: {
		// https://platform.claude.com/docs/en/models/fable-5-2/overview
		Input:                0.000008,  // $8.00 per million tokens
		Output:               0.000040,  // $40.00 per million tokens
		PromptCachingWrite5m: 0.000010,  // $10.00 per million tokens
		PromptCachingWrite1h: 0.000016,  // $16.00 per million tokens
		PromptCachingRead:    0.0000002, // $0.20 per million tokens
		ContextWindow:        1_000_000,
	},
	modelClaudeMythos52: {
		// https://platform.claude.com/docs/en/models/mythos-5-2/overview
		Input:                0.000008,  // $8.00 per million tokens
		Output:               0.000040,  // $40.00 per million tokens
		PromptCachingWrite5m: 0.000010,  // $10.00 per million tokens
		PromptCachingWrite1h: 0.000016,  // $16.00 per million tokens
		PromptCachingRead:    0.0000002, // $0.20 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeHaiku5_5: {
		// Base rates for prompts up to 100K tokens; longer prompts cost 5x.
		// https://platform.claude.com/docs/en/models/haiku-5-5/overview
		Input:                0.0000001,   // $0.10 per million tokens
		Output:               0.0000005,   // $0.50 per million tokens
		PromptCachingWrite5m: 0.000000125, // $0.125 per million tokens
		PromptCachingWrite1h: 0.0000002,   // $0.20 per million tokens
		PromptCachingRead:    0.00000001,  // $0.01 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeSonnet5_5: {
		Input:                0.000002,  // $2.00 per million tokens
		Output:               0.000010,  // $10.00 per million tokens
		PromptCachingWrite5m: 0.0000025, // $2.50 per million tokens
		PromptCachingWrite1h: 0.000004,  // $4.00 per million tokens
		PromptCachingRead:    0.0000001, // $0.10 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeSonnet5: {
		Input:                0.000002,  // $2.00 per million tokens
		Output:               0.000010,  // $10.00 per million tokens
		PromptCachingWrite5m: 0.0000025, // $2.50 per million tokens
		PromptCachingWrite1h: 0.000004,  // $4.00 per million tokens
		PromptCachingRead:    0.0000002, // $0.20 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeFable5_1: {
		Input:                0.000010,   // $10.00 per million tokens
		Output:               0.000050,   // $50.00 per million tokens
		PromptCachingWrite5m: 0.0000125,  // $12.50 per million tokens
		PromptCachingWrite1h: 0.000020,   // $20.00 per million tokens
		PromptCachingRead:    0.00000025, // $0.25 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeFable5: {
		Input:                0.000010,  // $10.00 per million tokens
		Output:               0.000050,  // $50.00 per million tokens
		PromptCachingWrite5m: 0.0000125, // $12.50 per million tokens
		PromptCachingWrite1h: 0.000020,  // $20.00 per million tokens
		PromptCachingRead:    0.000001,  // $1.00 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeOpus5_5: {
		Input:                0.000004,  // $4.00 per million tokens
		Output:               0.000020,  // $20.00 per million tokens
		PromptCachingWrite5m: 0.000005,  // $5.00 per million tokens
		PromptCachingWrite1h: 0.000008,  // $8.00 per million tokens
		PromptCachingRead:    0.0000002, // $0.20 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeOpus5: {
		Input:                0.000005,   // $5.00 per million tokens
		Output:               0.000025,   // $25.00 per million tokens
		PromptCachingWrite5m: 0.00000625, // $6.25 per million tokens
		PromptCachingWrite1h: 0.00001,    // $10.00 per million tokens
		PromptCachingRead:    0.0000005,  // $0.50 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeOpus4_8: {
		Input:                0.000005,   // $5.00 per million tokens
		Output:               0.000025,   // $25.00 per million tokens
		PromptCachingWrite5m: 0.00000625, // $6.25 per million tokens
		PromptCachingWrite1h: 0.00001,    // $10.00 per million tokens
		PromptCachingRead:    0.0000005,  // $0.50 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeSonnet4_6: {
		Input:                0.000003,   // $3.00 per million tokens
		Output:               0.000015,   // $15.00 per million tokens
		PromptCachingWrite5m: 0.00000375, // $3.75 per million tokens
		PromptCachingWrite1h: 0.000006,   // $6.00 per million tokens
		PromptCachingRead:    0.0000003,  // $0.30 per million tokens
		ContextWindow:        1_000_000,
	},
	modelClaudeSonnet45: {
		Input:                0.000003,   // $3.00 per million tokens
		Output:               0.000015,   // $15.00 per million tokens
		PromptCachingWrite5m: 0.00000375, // $3.75 per million tokens
		PromptCachingWrite1h: 0.000006,   // $6.00 per million tokens
		PromptCachingRead:    0.0000003,  // $0.30 per million tokens
		ContextWindow:        200_000,
	},
	modelClaudeSonnet4520250929: {
		Input:                0.000003,   // $3.00 per million tokens
		Output:               0.000015,   // $15.00 per million tokens
		PromptCachingWrite5m: 0.00000375, // $3.75 per million tokens
		PromptCachingWrite1h: 0.000006,   // $6.00 per million tokens
		PromptCachingRead:    0.0000003,  // $0.30 per million tokens
		ContextWindow:        200_000,
	},
	anthropic.ModelClaudeOpus4_5_20251101: {
		Input:                0.000005,   // $5.00 per million tokens
		Output:               0.000025,   // $25.00 per million tokens
		PromptCachingWrite5m: 0.00000625, // $6.25 per million tokens
		PromptCachingWrite1h: 0.00001,    // $10.00 per million tokens
		PromptCachingRead:    0.0000005,  // $0.50 per million tokens
		ContextWindow:        200_000,
	},
	anthropic.ModelClaudeOpus4_5: {
		Input:                0.000005,   // $5.00 per million tokens
		Output:               0.000025,   // $25.00 per million tokens
		PromptCachingWrite5m: 0.00000625, // $6.25 per million tokens
		PromptCachingWrite1h: 0.00001,    // $10.00 per million tokens
		PromptCachingRead:    0.0000005,  // $0.50 per million tokens
		ContextWindow:        200_000,
	},
	anthropic.ModelClaudeOpus4_7: {
		Input:                0.000005,   // $5.00 per million tokens
		Output:               0.000025,   // $25.00 per million tokens
		PromptCachingWrite5m: 0.00000625, // $6.25 per million tokens
		PromptCachingWrite1h: 0.00001,    // $10.00 per million tokens
		PromptCachingRead:    0.0000005,  // $0.50 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeOpus4_6: {
		Input:                0.000005,   // $5.00 per million tokens
		Output:               0.000025,   // $25.00 per million tokens
		PromptCachingWrite5m: 0.00000625, // $6.25 per million tokens
		PromptCachingWrite1h: 0.00001,    // $10.00 per million tokens
		PromptCachingRead:    0.0000005,  // $0.50 per million tokens
		ContextWindow:        1_000_000,
	},
	anthropic.ModelClaudeHaiku4_5: {
		Input:                0.000001,   // $1.00 per million tokens
		Output:               0.000005,   // $5.00 per million tokens
		PromptCachingWrite5m: 0.00000125, // $1.25 per million tokens
		PromptCachingWrite1h: 0.000002,   // $2.00 per million tokens
		PromptCachingRead:    0.0000001,  // $0.10 per million tokens
		ContextWindow:        200_000,
	},
	anthropic.ModelClaudeHaiku4_5_20251001: {
		Input:                0.000001,   // $1.00 per million tokens
		Output:               0.000005,   // $5.00 per million tokens
		PromptCachingWrite5m: 0.00000125, // $1.25 per million tokens
		PromptCachingWrite1h: 0.000002,   // $2.00 per million tokens
		PromptCachingRead:    0.0000001,  // $0.10 per million tokens
		ContextWindow:        200_000,
	},
	modelClaude35Haiku: {
		Input:                0.0000008,  // $0.80 per million tokens
		Output:               0.000004,   // $4.00 per million tokens
		PromptCachingWrite5m: 0.000001,   // $1.00 per million tokens
		PromptCachingWrite1h: 0.0000016,  // $1.60 per million tokens
		PromptCachingRead:    0.00000008, // $0.08 per million tokens
		ContextWindow:        200_000,
	},
	modelClaude35Haiku20241022: {
		Input:                0.0000008,  // $0.80 per million tokens
		Output:               0.000004,   // $4.00 per million tokens
		PromptCachingWrite5m: 0.000001,   // $1.00 per million tokens
		PromptCachingWrite1h: 0.0000016,  // $1.60 per million tokens
		PromptCachingRead:    0.00000008, // $0.08 per million tokens
		ContextWindow:        200_000,
	},
}

// getModelPricing returns the pricing information for a given model
func getModelPricing(model anthropic.Model) ModelPricing {
	// First try exact match
	if pricing, ok := ModelPricingMap[model]; ok {
		return pricing
	}
	// Try to find a match based on model family
	lowerModel := strings.ToLower(model)
	if strings.Contains(lowerModel, "claude-haiku-5-5") {
		return ModelPricingMap[anthropic.ModelClaudeHaiku5_5]
	} else if strings.Contains(lowerModel, "claude-sonnet-5-6") {
		return ModelPricingMap[modelClaudeSonnet56]
	} else if strings.Contains(lowerModel, "claude-sonnet-5-5") {
		return ModelPricingMap[anthropic.ModelClaudeSonnet5_5]
	} else if strings.Contains(lowerModel, "claude-sonnet-5") {
		return ModelPricingMap[anthropic.ModelClaudeSonnet5]
	} else if strings.Contains(lowerModel, "claude-fable-5-2") {
		return ModelPricingMap[modelClaudeFable52]
	} else if strings.Contains(lowerModel, "claude-mythos-5-2") {
		return ModelPricingMap[modelClaudeMythos52]
	} else if strings.Contains(lowerModel, "claude-fable-5-1") {
		return ModelPricingMap[anthropic.ModelClaudeFable5_1]
	} else if strings.Contains(lowerModel, "claude-fable-5") {
		return ModelPricingMap[anthropic.ModelClaudeFable5]
	} else if strings.Contains(lowerModel, "claude-opus-5-6") {
		return ModelPricingMap[modelClaudeOpus56]
	} else if strings.Contains(lowerModel, "claude-opus-5-5") {
		return ModelPricingMap[anthropic.ModelClaudeOpus5_5]
	} else if strings.Contains(lowerModel, "claude-opus-5") {
		return ModelPricingMap[anthropic.ModelClaudeOpus5]
	} else if strings.Contains(lowerModel, "claude-opus-4-8") {
		return ModelPricingMap[anthropic.ModelClaudeOpus4_8]
	} else if strings.Contains(lowerModel, "claude-sonnet-4-6") {
		return ModelPricingMap[anthropic.ModelClaudeSonnet4_6]
	} else if strings.Contains(lowerModel, "claude-sonnet-4-5") {
		return ModelPricingMap[modelClaudeSonnet45]
	} else if strings.Contains(lowerModel, "claude-opus-4-7") {
		return ModelPricingMap[anthropic.ModelClaudeOpus4_7]
	} else if strings.Contains(lowerModel, "claude-opus-4-6") {
		return ModelPricingMap[anthropic.ModelClaudeOpus4_6]
	} else if strings.Contains(lowerModel, "claude-opus-4-5") {
		return ModelPricingMap[anthropic.ModelClaudeOpus4_5_20251101]
	} else if strings.Contains(lowerModel, "claude-haiku-4-5") {
		return ModelPricingMap[anthropic.ModelClaudeHaiku4_5]
	} else if strings.Contains(lowerModel, "claude-3-5-haiku") {
		return ModelPricingMap[modelClaude35Haiku]
	}

	// Default to Claude Sonnet 4.6 pricing if no match
	return ModelPricingMap[anthropic.ModelClaudeSonnet4_6]
}

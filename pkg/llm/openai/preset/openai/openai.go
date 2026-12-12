// Package openai provides preset configurations for OpenAI models
package openai

import "github.com/jingkaihe/kodelet/pkg/types/llm"

// Models defines the OpenAI model categorization for reasoning and non-reasoning models
var Models = llm.CustomModels{
	Reasoning: []string{
		"gpt-6.3-astra",
		"gpt-6.2-astra",
		"gpt-6.2-sol",
		"gpt-6.1-terra",
		"gpt-6.1-sol",
		"gpt-6-astra",
		"gpt-6-sol",
		"gpt-6-luna",
		"gpt-5.6-sol",
		"gpt-5.6-terra",
		"gpt-5.6-luna",
		"gpt-5.5",
		"gpt-5.5-pro",
		"gpt-5.4",
		"gpt-5.4-pro",
		"gpt-5.4-mini",
		"gpt-5.4-nano",
		"gpt-5.2",
		"gpt-5.2-pro",
		"gpt-5",
		"gpt-5-mini",
		"gpt-5-nano",
		"gpt-5-chat-latest",
		"gpt-5.3-codex",
		"gpt-5.2-codex",
		"gpt-5.1-codex",
		"gpt-5.1-codex-max",
		"gpt-5.1-codex-mini",
		"o1",
		"o1-pro",
		"o1-mini",
		"o3",
		"o3-pro",
		"o3-mini",
		"o3-deep-research",
		"o4-mini",
		"o4-mini-deep-research",
	},
	NonReasoning: []string{
		"gpt-4.1",
		"gpt-4.1-mini",
		"gpt-4.1-nano",
		"gpt-4.5-preview",
		"gpt-4o",
		"gpt-4o-2024-05-13",
		"gpt-4o-mini",
		"gpt-4o-audio-preview",
		"gpt-4o-realtime-preview",
		"gpt-4o-mini-audio-preview",
		"gpt-4o-mini-realtime-preview",
		"gpt-4o-mini-search-preview",
		"gpt-4o-search-preview",
		"computer-use-preview",
		"gpt-image-1",
		"codex-mini-latest",
	},
}

// Pricing defines the pricing information for all OpenAI models
var Pricing = llm.CustomPricing{
	// https://developers.openai.com/api/docs/models/gpt-6.3-astra
	"gpt-6.3-astra": llm.ModelPricing{
		Input:                      0.000008,  // $8.00 per million tokens
		CachedInput:                0.0000004, // $0.40 per million tokens
		CacheWriteInput:            0.00001,   // $10.00 per million tokens
		Output:                     0.00004,   // $40.00 per million tokens
		LongContextInput:           0.000016,  // $16.00 per million tokens
		LongContextCachedInput:     0.0000008, // $0.80 per million tokens
		LongContextCacheWriteInput: 0.00002,   // $20.00 per million tokens
		LongContextOutput:          0.00006,   // $60.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	// https://developers.openai.com/api/docs/models/gpt-6.2-astra
	"gpt-6.2-astra": llm.ModelPricing{
		Input:                      0.000008,  // $8.00 per million tokens
		CachedInput:                0.0000004, // $0.40 per million tokens
		CacheWriteInput:            0.00001,   // $10.00 per million tokens
		Output:                     0.00004,   // $40.00 per million tokens
		LongContextInput:           0.000016,  // $16.00 per million tokens
		LongContextCachedInput:     0.0000008, // $0.80 per million tokens
		LongContextCacheWriteInput: 0.00002,   // $20.00 per million tokens
		LongContextOutput:          0.00006,   // $60.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	// https://developers.openai.com/api/docs/models/gpt-6.2-sol
	"gpt-6.2-sol": llm.ModelPricing{
		Input:                      0.000002,  // $2.00 per million tokens
		CachedInput:                0.0000001, // $0.10 per million tokens
		CacheWriteInput:            0.0000025, // $2.50 per million tokens
		Output:                     0.00001,   // $10.00 per million tokens
		LongContextInput:           0.000004,  // $4.00 per million tokens
		LongContextCachedInput:     0.0000002, // $0.20 per million tokens
		LongContextCacheWriteInput: 0.000005,  // $5.00 per million tokens
		LongContextOutput:          0.000015,  // $15.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6.1-terra": llm.ModelPricing{
		Input:                      0.000001,   // $1.00 per million tokens
		CachedInput:                0.00000005, // $0.05 per million tokens
		CacheWriteInput:            0.00000125, // $1.25 per million tokens
		Output:                     0.000005,   // $5.00 per million tokens
		LongContextInput:           0.000002,   // $2.00 per million tokens
		LongContextCachedInput:     0.0000001,  // $0.10 per million tokens
		LongContextCacheWriteInput: 0.0000025,  // $2.50 per million tokens
		LongContextOutput:          0.0000075,  // $7.50 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6.1-sol": llm.ModelPricing{
		Input:                      0.000002,  // $2.00 per million tokens
		CachedInput:                0.0000001, // $0.10 per million tokens
		CacheWriteInput:            0.0000025, // $2.50 per million tokens
		Output:                     0.00001,   // $10.00 per million tokens
		LongContextInput:           0.000004,  // $4.00 per million tokens
		LongContextCachedInput:     0.0000002, // $0.20 per million tokens
		LongContextCacheWriteInput: 0.000005,  // $5.00 per million tokens
		LongContextOutput:          0.000015,  // $15.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6-sol": llm.ModelPricing{
		Input:                      0.000002,  // $2.00 per million tokens
		CachedInput:                0.0000002, // $0.20 per million tokens
		CacheWriteInput:            0.0000025, // $2.50 per million tokens
		Output:                     0.00001,   // $10.00 per million tokens
		LongContextInput:           0.000004,  // $4.00 per million tokens
		LongContextCachedInput:     0.0000004, // $0.40 per million tokens
		LongContextCacheWriteInput: 0.000005,  // $5.00 per million tokens
		LongContextOutput:          0.000015,  // $15.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6-luna": llm.ModelPricing{
		Input:                      0.0000001,   // $0.10 per million tokens
		CachedInput:                0.00000001,  // $0.01 per million tokens
		CacheWriteInput:            0.000000125, // $0.125 per million tokens
		Output:                     0.0000005,   // $0.50 per million tokens
		LongContextInput:           0.0000002,   // $0.20 per million tokens
		LongContextCachedInput:     0.00000002,  // $0.02 per million tokens
		LongContextCacheWriteInput: 0.00000025,  // $0.25 per million tokens
		LongContextOutput:          0.00000075,  // $0.75 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6-astra": llm.ModelPricing{
		Input:                      0.00001,   // $10.00 per million tokens
		CachedInput:                0.000001,  // $1.00 per million tokens
		CacheWriteInput:            0.0000125, // $12.50 per million tokens
		Output:                     0.00005,   // $50.00 per million tokens
		LongContextInput:           0.00002,   // $20.00 per million tokens
		LongContextCachedInput:     0.000002,  // $2.00 per million tokens
		LongContextCacheWriteInput: 0.000025,  // $25.00 per million tokens
		LongContextOutput:          0.000075,  // $75.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-5.6-sol": llm.ModelPricing{
		Input:                      0.000005,   // $5.00 per million tokens
		CachedInput:                0.0000005,  // $0.50 per million tokens
		CacheWriteInput:            0.00000625, // $6.25 per million tokens
		Output:                     0.00003,    // $30.00 per million tokens
		LongContextInput:           0.00001,    // $10.00 per million tokens
		LongContextCachedInput:     0.000001,   // $1.00 per million tokens
		LongContextCacheWriteInput: 0.0000125,  // $12.50 per million tokens
		LongContextOutput:          0.000045,   // $45.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-5.6-terra": llm.ModelPricing{
		Input:                      0.0000025,   // $2.50 per million tokens
		CachedInput:                0.00000025,  // $0.25 per million tokens
		CacheWriteInput:            0.000003125, // $3.125 per million tokens
		Output:                     0.000015,    // $15.00 per million tokens
		LongContextInput:           0.000005,    // $5.00 per million tokens
		LongContextCachedInput:     0.0000005,   // $0.50 per million tokens
		LongContextCacheWriteInput: 0.00000625,  // $6.25 per million tokens
		LongContextOutput:          0.0000225,   // $22.50 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-5.6-luna": llm.ModelPricing{
		Input:                      0.000001,   // $1.00 per million tokens
		CachedInput:                0.0000001,  // $0.10 per million tokens
		CacheWriteInput:            0.00000125, // $1.25 per million tokens
		Output:                     0.000006,   // $6.00 per million tokens
		LongContextInput:           0.000002,   // $2.00 per million tokens
		LongContextCachedInput:     0.0000002,  // $0.20 per million tokens
		LongContextCacheWriteInput: 0.0000025,  // $2.50 per million tokens
		LongContextOutput:          0.000009,   // $9.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-5.5": llm.ModelPricing{
		Input:                  0.000005,  // $5.00 per million tokens
		CachedInput:            0.0000005, // $0.50 per million tokens
		Output:                 0.00003,   // $30.00 per million tokens
		LongContextInput:       0.00001,   // $10.00 per million tokens
		LongContextCachedInput: 0.000001,  // $1.00 per million tokens
		LongContextOutput:      0.000045,  // $45.00 per million tokens
		LongContextThreshold:   272_000,
		ContextWindow:          1_050_000,
	},
	"gpt-5.5-pro": llm.ModelPricing{
		Input:                0.00003, // $30.00 per million tokens
		Output:               0.00018, // $180.00 per million tokens
		LongContextInput:     0.00006, // $60.00 per million tokens
		LongContextOutput:    0.00027, // $270.00 per million tokens
		LongContextThreshold: 272_000,
		ContextWindow:        1_050_000,
	},
	"gpt-5.4": llm.ModelPricing{
		Input:                  0.0000025,  // $2.50 per million tokens
		CachedInput:            0.00000025, // $0.25 per million tokens
		Output:                 0.000015,   // $15.00 per million tokens
		LongContextInput:       0.000005,   // $5.00 per million tokens
		LongContextCachedInput: 0.0000005,  // $0.50 per million tokens
		LongContextOutput:      0.0000225,  // $22.50 per million tokens
		LongContextThreshold:   272_000,
		ContextWindow:          1_050_000,
	},
	"gpt-5.4-pro": llm.ModelPricing{
		Input:                0.00003, // $30.00 per million tokens
		Output:               0.00018, // $180.00 per million tokens
		LongContextInput:     0.00006, // $60.00 per million tokens
		LongContextOutput:    0.00027, // $270.00 per million tokens
		LongContextThreshold: 272_000,
		ContextWindow:        1_050_000,
	},
	"gpt-5.4-mini": llm.ModelPricing{
		Input:         0.00000075,  // $0.75 per million tokens
		CachedInput:   0.000000075, // $0.075 per million tokens
		Output:        0.0000045,   // $4.50 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.4-nano": llm.ModelPricing{
		Input:         0.0000002,  // $0.20 per million tokens
		CachedInput:   0.00000002, // $0.02 per million tokens
		Output:        0.00000125, // $1.25 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.3-codex": llm.ModelPricing{
		Input:         0.00000175,  // $1.75 per million tokens
		CachedInput:   0.000000175, // $0.175 per million tokens
		Output:        0.000014,    // $14.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.2-codex": llm.ModelPricing{
		Input:         0.00000175,  // $1.75 per million tokens
		CachedInput:   0.000000175, // $0.175 per million tokens
		Output:        0.000014,    // $14.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.2": llm.ModelPricing{
		Input:         0.00000175,  // $1.75 per million tokens
		CachedInput:   0.000000175, // $0.175 per million tokens
		Output:        0.000014,    // $14.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.2-pro": llm.ModelPricing{
		Input:         0.000021, // $21.00 per million tokens
		Output:        0.000168, // $168.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5": llm.ModelPricing{
		Input:         0.00000125,  // $1.25 per million tokens
		CachedInput:   0.000000125, // $0.125 per million tokens
		Output:        0.00001,     // $10.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5-mini": llm.ModelPricing{
		Input:         0.00000025,  // $0.25 per million tokens
		CachedInput:   0.000000025, // $0.025 per million tokens
		Output:        0.000002,    // $2.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5-nano": llm.ModelPricing{
		Input:         0.00000005,  // $0.05 per million tokens
		CachedInput:   0.000000005, // $0.005 per million tokens
		Output:        0.0000004,   // $0.40 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5-chat-latest": llm.ModelPricing{
		Input:         0.00000125,  // $1.25 per million tokens
		CachedInput:   0.000000125, // $0.125 per million tokens
		Output:        0.00001,     // $10.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.1-codex": llm.ModelPricing{
		Input:         0.00000125,  // $1.25 per million tokens
		CachedInput:   0.000000125, // $0.125 per million tokens
		Output:        0.00001,     // $10.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.1-codex-max": llm.ModelPricing{
		Input:         0.00000125,  // $1.25 per million tokens
		CachedInput:   0.000000125, // $0.125 per million tokens
		Output:        0.00001,     // $10.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-5.1-codex-mini": llm.ModelPricing{
		Input:         0.00000025,  // $0.25 per million tokens
		CachedInput:   0.000000025, // $0.025 per million tokens
		Output:        0.000002,    // $2.00 per million tokens
		ContextWindow: 400_000,
	},
	"gpt-4.1": llm.ModelPricing{
		Input:         0.000002,  // $2.00 per million tokens
		CachedInput:   0.0000005, // $0.50 per million tokens
		Output:        0.000008,  // $8.00 per million tokens
		ContextWindow: 1047576,
	},
	"gpt-4.1-mini": llm.ModelPricing{
		Input:         0.0000004, // $0.40 per million tokens
		CachedInput:   0.0000001, // $0.10 per million tokens
		Output:        0.0000016, // $1.60 per million tokens
		ContextWindow: 1047576,
	},
	"gpt-4.1-nano": llm.ModelPricing{
		Input:         0.0000001,   // $0.10 per million tokens
		CachedInput:   0.000000025, // $0.025 per million tokens
		Output:        0.0000004,   // $0.40 per million tokens
		ContextWindow: 1047576,
	},
	"gpt-4.5-preview": llm.ModelPricing{
		Input:         0.000075,  // $75.00 per million tokens
		CachedInput:   0.0000375, // $37.50 per million tokens
		Output:        0.00015,   // $150.00 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o": llm.ModelPricing{
		Input:         0.0000025,  // $2.50 per million tokens
		CachedInput:   0.00000125, // $1.25 per million tokens
		Output:        0.00001,    // $10.00 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o-2024-05-13": llm.ModelPricing{
		Input:         0.000005, // $5.00 per million tokens
		Output:        0.000015, // $15.00 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o-audio-preview": llm.ModelPricing{
		Input:         0.0000025, // $2.50 per million tokens
		Output:        0.00001,   // $10.00 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o-realtime-preview": llm.ModelPricing{
		Input:         0.000005,  // $5.00 per million tokens
		CachedInput:   0.0000025, // $2.50 per million tokens
		Output:        0.00002,   // $20.00 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o-mini": llm.ModelPricing{
		Input:         0.00000015,  // $0.15 per million tokens
		CachedInput:   0.000000075, // $0.075 per million tokens
		Output:        0.0000006,   // $0.60 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o-mini-audio-preview": llm.ModelPricing{
		Input:         0.00000015, // $0.15 per million tokens
		Output:        0.0000006,  // $0.60 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o-mini-realtime-preview": llm.ModelPricing{
		Input:         0.0000006, // $0.60 per million tokens
		CachedInput:   0.0000003, // $0.30 per million tokens
		Output:        0.0000024, // $2.40 per million tokens
		ContextWindow: 128_000,
	},
	"o1": llm.ModelPricing{
		Input:         0.000015,  // $15.00 per million tokens
		CachedInput:   0.0000075, // $7.50 per million tokens
		Output:        0.00006,   // $60.00 per million tokens
		ContextWindow: 128_000,
	},
	"o1-pro": llm.ModelPricing{
		Input:         0.00015, // $150.00 per million tokens
		Output:        0.0006,  // $600.00 per million tokens
		ContextWindow: 128_000,
	},
	"o3": llm.ModelPricing{
		Input:         0.000002,  // $2.00 per million tokens
		CachedInput:   0.0000005, // $0.50 per million tokens
		Output:        0.000008,  // $8.00 per million tokens
		ContextWindow: 200_000,
	},
	"o4-mini": llm.ModelPricing{
		Input:         0.0000011,   // $1.10 per million tokens
		CachedInput:   0.000000275, // $0.275 per million tokens
		Output:        0.0000044,   // $4.40 per million tokens
		ContextWindow: 200_000,
	},
	"o3-mini": llm.ModelPricing{
		Input:         0.0000011,  // $1.10 per million tokens
		CachedInput:   0.00000055, // $0.55 per million tokens
		Output:        0.0000044,  // $4.40 per million tokens
		ContextWindow: 200_000,
	},
	"o1-mini": llm.ModelPricing{
		Input:         0.0000011,  // $1.10 per million tokens
		CachedInput:   0.00000055, // $0.55 per million tokens
		Output:        0.0000044,  // $4.40 per million tokens
		ContextWindow: 128_000,
	},
	"codex-mini-latest": llm.ModelPricing{
		Input:         0.0000015,   // $1.50 per million tokens
		CachedInput:   0.000000375, // $0.375 per million tokens
		Output:        0.000006,    // $6.00 per million tokens
		ContextWindow: 200_000,
	},
	"gpt-4o-mini-search-preview": llm.ModelPricing{
		Input:         0.00000015, // $0.15 per million tokens
		Output:        0.0000006,  // $0.60 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-4o-search-preview": llm.ModelPricing{
		Input:         0.0000025, // $2.50 per million tokens
		Output:        0.00001,   // $10.00 per million tokens
		ContextWindow: 128_000,
	},
	"computer-use-preview": llm.ModelPricing{
		Input:         0.000003, // $3.00 per million tokens
		Output:        0.000012, // $12.00 per million tokens
		ContextWindow: 128_000,
	},
	"gpt-image-1": llm.ModelPricing{
		Input:         0.000005,   // $5.00 per million tokens
		CachedInput:   0.00000125, // $1.25 per million tokens
		ContextWindow: 128_000,
	},
	"o3-pro": llm.ModelPricing{
		Input:         0.00002, // $20.00 per million tokens
		Output:        0.00008, // $80.00 per million tokens
		ContextWindow: 200_000,
	},
	"o3-deep-research": llm.ModelPricing{
		Input:         0.00001,   // $10.00 per million tokens
		CachedInput:   0.0000025, // $2.50 per million tokens
		Output:        0.00004,   // $40.00 per million tokens
		ContextWindow: 200_000,
	},
	"o4-mini-deep-research": llm.ModelPricing{
		Input:         0.000002,  // $2.00 per million tokens
		CachedInput:   0.0000005, // $0.50 per million tokens
		Output:        0.000008,  // $8.00 per million tokens
		ContextWindow: 200_000,
	},
}

// PriorityPricing defines explicit priority-tier pricing for models where
// OpenAI's pricing table publishes a separate priority rate. Models absent from
// this map use their standard pricing.
var PriorityPricing = llm.CustomPricing{
	// GPT-6.3 Astra fast mode (sent as priority) costs 2x standard pricing.
	// https://developers.openai.com/api/docs/models/gpt-6.3-astra
	"gpt-6.3-astra": llm.ModelPricing{
		Input:                      0.000016,  // $16.00 per million tokens
		CachedInput:                0.0000008, // $0.80 per million tokens
		CacheWriteInput:            0.00002,   // $20.00 per million tokens
		Output:                     0.00008,   // $80.00 per million tokens
		LongContextInput:           0.000032,  // $32.00 per million tokens
		LongContextCachedInput:     0.0000016, // $1.60 per million tokens
		LongContextCacheWriteInput: 0.00004,   // $40.00 per million tokens
		LongContextOutput:          0.00012,   // $120.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	// GPT-6.2 Astra fast mode (sent as priority) costs 2x standard pricing.
	// https://developers.openai.com/api/docs/models/gpt-6.2-astra
	"gpt-6.2-astra": llm.ModelPricing{
		Input:                      0.000016,  // $16.00 per million tokens
		CachedInput:                0.0000008, // $0.80 per million tokens
		CacheWriteInput:            0.00002,   // $20.00 per million tokens
		Output:                     0.00008,   // $80.00 per million tokens
		LongContextInput:           0.000032,  // $32.00 per million tokens
		LongContextCachedInput:     0.0000016, // $1.60 per million tokens
		LongContextCacheWriteInput: 0.00004,   // $40.00 per million tokens
		LongContextOutput:          0.00012,   // $120.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	// GPT-6.2 Sol fast mode (sent as priority) costs 2x standard pricing.
	// https://developers.openai.com/api/docs/models/gpt-6.2-sol
	"gpt-6.2-sol": llm.ModelPricing{
		Input:                      0.000004,  // $4.00 per million tokens
		CachedInput:                0.0000002, // $0.20 per million tokens
		CacheWriteInput:            0.000005,  // $5.00 per million tokens
		Output:                     0.00002,   // $20.00 per million tokens
		LongContextInput:           0.000008,  // $8.00 per million tokens
		LongContextCachedInput:     0.0000004, // $0.40 per million tokens
		LongContextCacheWriteInput: 0.00001,   // $10.00 per million tokens
		LongContextOutput:          0.00003,   // $30.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	// GPT-6.1 Terra fast mode (sent as priority) costs 2x standard pricing.
	// https://developers.openai.com/api/docs/models/gpt-6.1-terra
	"gpt-6.1-terra": llm.ModelPricing{
		Input:                      0.000002,  // $2.00 per million tokens
		CachedInput:                0.0000001, // $0.10 per million tokens
		CacheWriteInput:            0.0000025, // $2.50 per million tokens
		Output:                     0.00001,   // $10.00 per million tokens
		LongContextInput:           0.000004,  // $4.00 per million tokens
		LongContextCachedInput:     0.0000002, // $0.20 per million tokens
		LongContextCacheWriteInput: 0.000005,  // $5.00 per million tokens
		LongContextOutput:          0.000015,  // $15.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6.1-sol": llm.ModelPricing{
		Input:                      0.000004,  // $4.00 per million tokens
		CachedInput:                0.0000002, // $0.20 per million tokens
		CacheWriteInput:            0.000005,  // $5.00 per million tokens
		Output:                     0.00002,   // $20.00 per million tokens
		LongContextInput:           0.000008,  // $8.00 per million tokens
		LongContextCachedInput:     0.0000004, // $0.40 per million tokens
		LongContextCacheWriteInput: 0.00001,   // $10.00 per million tokens
		LongContextOutput:          0.00003,   // $30.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6-sol": llm.ModelPricing{
		Input:                      0.000004,  // $4.00 per million tokens
		CachedInput:                0.0000004, // $0.40 per million tokens
		CacheWriteInput:            0.000005,  // $5.00 per million tokens
		Output:                     0.00002,   // $20.00 per million tokens
		LongContextInput:           0.000008,  // $8.00 per million tokens
		LongContextCachedInput:     0.0000008, // $0.80 per million tokens
		LongContextCacheWriteInput: 0.00001,   // $10.00 per million tokens
		LongContextOutput:          0.00003,   // $30.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6-luna": llm.ModelPricing{
		Input:                      0.0000002,  // $0.20 per million tokens
		CachedInput:                0.00000002, // $0.02 per million tokens
		CacheWriteInput:            0.00000025, // $0.25 per million tokens
		Output:                     0.000001,   // $1.00 per million tokens
		LongContextInput:           0.0000004,  // $0.40 per million tokens
		LongContextCachedInput:     0.00000004, // $0.04 per million tokens
		LongContextCacheWriteInput: 0.0000005,  // $0.50 per million tokens
		LongContextOutput:          0.0000015,  // $1.50 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6-astra": llm.ModelPricing{
		Input:                      0.00002,  // $20.00 per million tokens
		CachedInput:                0.000002, // $2.00 per million tokens
		CacheWriteInput:            0.000025, // $25.00 per million tokens
		Output:                     0.0001,   // $100.00 per million tokens
		LongContextInput:           0.00004,  // $40.00 per million tokens
		LongContextCachedInput:     0.000004, // $4.00 per million tokens
		LongContextCacheWriteInput: 0.00005,  // $50.00 per million tokens
		LongContextOutput:          0.00015,  // $150.00 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-5.6-sol": llm.ModelPricing{
		Input:           0.00001,   // $10.00 per million tokens
		CachedInput:     0.000001,  // $1.00 per million tokens
		CacheWriteInput: 0.0000125, // $12.50 per million tokens
		Output:          0.00006,   // $60.00 per million tokens
		ContextWindow:   1_050_000,
	},
	"gpt-5.6-terra": llm.ModelPricing{
		Input:           0.000005,  // $5.00 per million tokens
		CachedInput:     0.0000005, // $0.50 per million tokens
		CacheWriteInput: 0.00000625,
		Output:          0.00003, // $30.00 per million tokens
		ContextWindow:   1_050_000,
	},
	"gpt-5.6-luna": llm.ModelPricing{
		Input:           0.000002,  // $2.00 per million tokens
		CachedInput:     0.0000002, // $0.20 per million tokens
		CacheWriteInput: 0.0000025, // $2.50 per million tokens
		Output:          0.000012,  // $12.00 per million tokens
		ContextWindow:   1_050_000,
	},
}

// FlexPricing defines explicit flex-tier pricing for GPT-6 Sol and Luna.
// Models absent from this map retain their standard pricing.
var FlexPricing = llm.CustomPricing{
	"gpt-6-sol": llm.ModelPricing{
		Input:                      0.000001,   // $1.00 per million tokens
		CachedInput:                0.0000001,  // $0.10 per million tokens
		CacheWriteInput:            0.00000125, // $1.25 per million tokens
		Output:                     0.000005,   // $5.00 per million tokens
		LongContextInput:           0.000002,   // $2.00 per million tokens
		LongContextCachedInput:     0.0000002,  // $0.20 per million tokens
		LongContextCacheWriteInput: 0.0000025,  // $2.50 per million tokens
		LongContextOutput:          0.0000075,  // $7.50 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
	"gpt-6-luna": llm.ModelPricing{
		Input:                      0.00000005,   // $0.05 per million tokens
		CachedInput:                0.000000005,  // $0.005 per million tokens
		CacheWriteInput:            0.0000000625, // $0.0625 per million tokens
		Output:                     0.00000025,   // $0.25 per million tokens
		LongContextInput:           0.0000001,    // $0.10 per million tokens
		LongContextCachedInput:     0.00000001,   // $0.01 per million tokens
		LongContextCacheWriteInput: 0.000000125,  // $0.125 per million tokens
		LongContextOutput:          0.000000375,  // $0.375 per million tokens
		LongContextThreshold:       272_000,
		ContextWindow:              1_050_000,
	},
}

func PricingForServiceTier(serviceTier llm.OpenAIServiceTier) llm.CustomPricing {
	pricing := make(llm.CustomPricing, len(Pricing))
	for model, modelPricing := range Pricing {
		pricing[model] = modelPricing
	}

	tier, ok := llm.ParseOpenAIServiceTier(string(serviceTier))
	if !ok {
		return pricing
	}

	switch tier {
	case llm.OpenAIServiceTierFast, llm.OpenAIServiceTierPriority:
		for model, modelPricing := range PriorityPricing {
			pricing[model] = modelPricing
		}
	case llm.OpenAIServiceTierFlex:
		for model, modelPricing := range FlexPricing {
			pricing[model] = modelPricing
		}
	}

	return pricing
}

// BaseURL is the API endpoint for OpenAI models
const BaseURL = "https://api.openai.com/v1"

// DefaultModel is the default model for OpenAI and Codex.
const DefaultModel = "gpt-6-astra"

// APIKeyEnvVar is the environment variable name for the OpenAI API key
const APIKeyEnvVar = "OPENAI_API_KEY"

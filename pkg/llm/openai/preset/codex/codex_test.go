package codex

import (
	"strings"
	"testing"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModels(t *testing.T) {
	assert.Equal(t, "gpt-6-astra", DefaultModel)
	assert.Contains(t, Models.Reasoning, "gpt-6.3-astra")
	assert.Contains(t, Models.Reasoning, "gpt-6.2-astra")
	assert.Contains(t, Models.Reasoning, "gpt-6.2-sol")
	assert.Contains(t, Models.Reasoning, "gpt-6.1-terra")
	assert.Contains(t, Models.Reasoning, "gpt-6.1-sol")
	assert.Contains(t, Models.Reasoning, "gpt-6-astra")
	assert.Contains(t, Models.Reasoning, "gpt-6-sol")
	assert.Contains(t, Models.Reasoning, "gpt-6-luna")
	assert.Contains(t, Models.Reasoning, "gpt-5.6-sol")
	assert.Contains(t, Models.Reasoning, "gpt-5.6-terra")
	assert.Contains(t, Models.Reasoning, "gpt-5.6-luna")
	assert.Contains(t, Models.Reasoning, "gpt-5.5")
	assert.Contains(t, Models.Reasoning, "gpt-5.3-codex")
	assert.Contains(t, Models.Reasoning, "gpt-5.4")
	assert.Contains(t, Models.Reasoning, "gpt-5.4-mini")
	assert.Contains(t, Models.Reasoning, "gpt-5.3-codex-spark")
	assert.Contains(t, Models.Reasoning, "gpt-5.2-codex")
	assert.Contains(t, Models.Reasoning, "gpt-5.2")
	assert.Contains(t, Models.Reasoning, "gpt-5.1-codex-max")
	assert.Contains(t, Models.Reasoning, "gpt-5.1-codex-mini")
	assert.Empty(t, Models.NonReasoning)
}

func TestPricing(t *testing.T) {
	assert.Contains(t, Pricing, "gpt-6-astra")
	assert.Contains(t, Pricing, "gpt-5.6-sol")
	assert.Contains(t, Pricing, "gpt-5.6-terra")
	assert.Contains(t, Pricing, "gpt-5.6-luna")
	assert.Contains(t, Pricing, "gpt-5.5")
	assert.Contains(t, Pricing, "gpt-5.3-codex")
	assert.Contains(t, Pricing, "gpt-5.4")
	assert.Contains(t, Pricing, "gpt-5.4-mini")
	assert.Contains(t, Pricing, "gpt-5.3-codex-spark")
	assert.Contains(t, Pricing, "gpt-5.2-codex")
	assert.Contains(t, Pricing, "gpt-5.2")
	assert.Contains(t, Pricing, "gpt-5.1-codex-max")
	assert.Contains(t, Pricing, "gpt-5.1-codex-mini")

	gpt6Astra := Pricing["gpt-6-astra"]
	assert.Equal(t, 0.00001, gpt6Astra.Input)
	assert.Equal(t, 0.000001, gpt6Astra.CachedInput)
	assert.Zero(t, gpt6Astra.CacheWriteInput)
	assert.Equal(t, 0.00005, gpt6Astra.Output)
	assert.Equal(t, 272_000, gpt6Astra.ContextWindow)

	gpt63Astra := Pricing["gpt-6.3-astra"]
	assert.Equal(t, 0.000008, gpt63Astra.Input)
	assert.Equal(t, 0.0000004, gpt63Astra.CachedInput)
	assert.Zero(t, gpt63Astra.CacheWriteInput)
	assert.Equal(t, 0.00004, gpt63Astra.Output)
	assert.Zero(t, gpt63Astra.LongContextThreshold)
	assert.Equal(t, 272_000, gpt63Astra.ContextWindow)

	gpt62Astra := Pricing["gpt-6.2-astra"]
	assert.Equal(t, 0.000008, gpt62Astra.Input)
	assert.Equal(t, 0.0000004, gpt62Astra.CachedInput)
	assert.Zero(t, gpt62Astra.CacheWriteInput)
	assert.Equal(t, 0.00004, gpt62Astra.Output)
	assert.Zero(t, gpt62Astra.LongContextThreshold)
	assert.Equal(t, 272_000, gpt62Astra.ContextWindow)

	gpt56Sol := Pricing["gpt-5.6-sol"]
	assert.Equal(t, 0.000005, gpt56Sol.Input)
	assert.Equal(t, 0.0000005, gpt56Sol.CachedInput)
	assert.Equal(t, 0.00000625, gpt56Sol.CacheWriteInput)
	assert.Equal(t, 0.00003, gpt56Sol.Output)
	assert.Equal(t, 272_000, gpt56Sol.ContextWindow)

	gpt56Terra := Pricing["gpt-5.6-terra"]
	assert.Equal(t, 0.0000025, gpt56Terra.Input)
	assert.Equal(t, 0.00000025, gpt56Terra.CachedInput)
	assert.Equal(t, 0.000003125, gpt56Terra.CacheWriteInput)
	assert.Equal(t, 0.000015, gpt56Terra.Output)
	assert.Equal(t, 272_000, gpt56Terra.ContextWindow)

	gpt56Luna := Pricing["gpt-5.6-luna"]
	assert.Equal(t, 0.000001, gpt56Luna.Input)
	assert.Equal(t, 0.0000001, gpt56Luna.CachedInput)
	assert.Equal(t, 0.00000125, gpt56Luna.CacheWriteInput)
	assert.Equal(t, 0.000006, gpt56Luna.Output)
	assert.Equal(t, 272_000, gpt56Luna.ContextWindow)

	gpt55 := Pricing["gpt-5.5"]
	assert.Equal(t, 0.000005, gpt55.Input)
	assert.Equal(t, 0.0000005, gpt55.CachedInput)
	assert.Equal(t, 0.00003, gpt55.Output)
	assert.Equal(t, 0, gpt55.LongContextThreshold)

	gpt53Codex := Pricing["gpt-5.3-codex"]
	assert.Equal(t, 0.00000175, gpt53Codex.Input)
	assert.Equal(t, 0.000000175, gpt53Codex.CachedInput)
	assert.Equal(t, 0.000014, gpt53Codex.Output)

	gpt54Mini := Pricing["gpt-5.4-mini"]
	assert.Equal(t, 0.00000075, gpt54Mini.Input)
	assert.Equal(t, 0.000000075, gpt54Mini.CachedInput)
	assert.Equal(t, 0.0000045, gpt54Mini.Output)

	legacyMini := Pricing["gpt-5.1-codex-mini"]
	assert.Equal(t, 0.00000025, legacyMini.Input)
	assert.Equal(t, 0.000000025, legacyMini.CachedInput)
	assert.Equal(t, 0.000002, legacyMini.Output)

	for model, price := range Pricing {
		assert.Greater(t, price.Input, 0.0)
		assert.Greater(t, price.CachedInput, 0.0)
		if strings.HasPrefix(model, "gpt-5.6-") {
			assert.Greater(t, price.CacheWriteInput, 0.0)
		}
		assert.Greater(t, price.Output, 0.0)
		if model == "gpt-6.2-sol" || model == "gpt-6.1-terra" || model == "gpt-6.1-sol" ||
			model == "gpt-6-sol" || model == "gpt-6-luna" {
			// Exact rates and long-context behavior are covered below.
			continue
		}
		assert.Equal(t, 0, price.LongContextThreshold, "Codex pricing for %s should stay in the flat context band", model)
		assert.Equal(t, price.Input, price.ForPromptTokens(1_000_000).Input)
		assert.Equal(t, price.CachedInput, price.ForPromptTokens(1_000_000).CachedInput)
		assert.Equal(t, price.CacheWriteInput, price.ForPromptTokens(1_000_000).CacheWriteInput)
		assert.Equal(t, price.Output, price.ForPromptTokens(1_000_000).Output)
		if model == "gpt-5.3-codex-spark" {
			assert.Equal(t, 128_000, price.ContextWindow)
			continue
		}
		assert.Equal(t, 272_000, price.ContextWindow)
	}
}

func TestPricingForServiceTier(t *testing.T) {
	standard := PricingForServiceTier(llmtypes.OpenAIServiceTierDefault)
	priority := PricingForServiceTier(llmtypes.OpenAIServiceTierPriority)
	fast := PricingForServiceTier(llmtypes.OpenAIServiceTierFast)
	flex := PricingForServiceTier(llmtypes.OpenAIServiceTierFlex)

	require.Equal(t, Pricing["gpt-5.3-codex"], standard["gpt-5.3-codex"])
	require.Equal(t, priority["gpt-5.3-codex"], fast["gpt-5.3-codex"])
	require.Equal(t, standard["gpt-6-astra"], flex["gpt-6-astra"])
	assert.Equal(t, 0.0000035, priority["gpt-5.3-codex"].Input)
	assert.Equal(t, 0.00000035, priority["gpt-5.3-codex"].CachedInput)
	assert.Equal(t, 0.000028, priority["gpt-5.3-codex"].Output)

	assert.Equal(t, 0.000025, priority["gpt-6-astra"].Input)
	assert.Equal(t, 0.0000025, priority["gpt-6-astra"].CachedInput)
	assert.Zero(t, priority["gpt-6-astra"].CacheWriteInput)
	assert.Equal(t, 0.000125, priority["gpt-6-astra"].Output)
	assert.Equal(t, 272_000, priority["gpt-6-astra"].ContextWindow)

	require.Equal(t, priority["gpt-6.3-astra"], fast["gpt-6.3-astra"])
	require.Equal(t, standard["gpt-6.3-astra"], flex["gpt-6.3-astra"])
	assert.Equal(t, 0.000016, priority["gpt-6.3-astra"].Input)
	assert.Equal(t, 0.0000008, priority["gpt-6.3-astra"].CachedInput)
	assert.Zero(t, priority["gpt-6.3-astra"].CacheWriteInput)
	assert.Equal(t, 0.00008, priority["gpt-6.3-astra"].Output)
	assert.Equal(t, 272_000, priority["gpt-6.3-astra"].ContextWindow)

	require.Equal(t, priority["gpt-6.2-astra"], fast["gpt-6.2-astra"])
	require.Equal(t, standard["gpt-6.2-astra"], flex["gpt-6.2-astra"])
	assert.Equal(t, 0.000016, priority["gpt-6.2-astra"].Input)
	assert.Equal(t, 0.0000008, priority["gpt-6.2-astra"].CachedInput)
	assert.Zero(t, priority["gpt-6.2-astra"].CacheWriteInput)
	assert.Equal(t, 0.00008, priority["gpt-6.2-astra"].Output)
	assert.Equal(t, 272_000, priority["gpt-6.2-astra"].ContextWindow)

	assert.Equal(t, 0.00001, priority["gpt-5.6-sol"].Input)
	assert.Equal(t, 0.000001, priority["gpt-5.6-sol"].CachedInput)
	assert.Equal(t, 0.0000125, priority["gpt-5.6-sol"].CacheWriteInput)
	assert.Equal(t, 0.00006, priority["gpt-5.6-sol"].Output)
	assert.Equal(t, 272_000, priority["gpt-5.6-sol"].ContextWindow)

	assert.Equal(t, 0.000005, priority["gpt-5.6-terra"].Input)
	assert.Equal(t, 0.0000005, priority["gpt-5.6-terra"].CachedInput)
	assert.Equal(t, 0.00000625, priority["gpt-5.6-terra"].CacheWriteInput)
	assert.Equal(t, 0.00003, priority["gpt-5.6-terra"].Output)

	assert.Equal(t, 0.000002, priority["gpt-5.6-luna"].Input)
	assert.Equal(t, 0.0000002, priority["gpt-5.6-luna"].CachedInput)
	assert.Equal(t, 0.0000025, priority["gpt-5.6-luna"].CacheWriteInput)
	assert.Equal(t, 0.000012, priority["gpt-5.6-luna"].Output)

	assert.Equal(t, 0.0000125, priority["gpt-5.5"].Input)
	assert.Equal(t, 0.00000125, priority["gpt-5.5"].CachedInput)
	assert.Equal(t, 0.000075, priority["gpt-5.5"].Output)

	assert.Equal(t, 272_000, priority["gpt-5.5"].ContextWindow)
	assert.Equal(t, 0, priority["gpt-5.5"].LongContextThreshold)
}

func TestGPT6Pricing(t *testing.T) {
	tests := []struct {
		model    string
		standard llmtypes.ModelPricing
		priority llmtypes.ModelPricing
	}{
		{
			model: "gpt-6.2-sol",
			standard: llmtypes.ModelPricing{
				Input:                  0.000002,
				CachedInput:            0.0000001,
				Output:                 0.00001,
				LongContextInput:       0.000004,
				LongContextCachedInput: 0.0000002,
				LongContextOutput:      0.000015,
				LongContextThreshold:   272_000,
				ContextWindow:          500_000,
			},
			priority: llmtypes.ModelPricing{
				Input:                  0.000004,
				CachedInput:            0.0000002,
				Output:                 0.00002,
				LongContextInput:       0.000008,
				LongContextCachedInput: 0.0000004,
				LongContextOutput:      0.00003,
				LongContextThreshold:   272_000,
				ContextWindow:          500_000,
			},
		},
		{
			model: "gpt-6.1-terra",
			standard: llmtypes.ModelPricing{
				Input:                  0.000001,
				CachedInput:            0.00000005,
				Output:                 0.000005,
				LongContextInput:       0.000002,
				LongContextCachedInput: 0.0000001,
				LongContextOutput:      0.0000075,
				LongContextThreshold:   272_000,
				ContextWindow:          500_000,
			},
			priority: llmtypes.ModelPricing{
				Input:                  0.000002,
				CachedInput:            0.0000001,
				Output:                 0.00001,
				LongContextInput:       0.000004,
				LongContextCachedInput: 0.0000002,
				LongContextOutput:      0.000015,
				LongContextThreshold:   272_000,
				ContextWindow:          500_000,
			},
		},
		{
			model: "gpt-6.1-sol",
			standard: llmtypes.ModelPricing{
				Input:                  0.000002,
				CachedInput:            0.0000001,
				Output:                 0.00001,
				LongContextInput:       0.000004,
				LongContextCachedInput: 0.0000002,
				LongContextOutput:      0.000015,
				LongContextThreshold:   272_000,
				ContextWindow:          500_000,
			},
			priority: llmtypes.ModelPricing{
				Input:                  0.000004,
				CachedInput:            0.0000002,
				Output:                 0.00002,
				LongContextInput:       0.000008,
				LongContextCachedInput: 0.0000004,
				LongContextOutput:      0.00003,
				LongContextThreshold:   272_000,
				ContextWindow:          500_000,
			},
		},
		{
			model: "gpt-6-sol",
			standard: llmtypes.ModelPricing{
				Input:                  0.000002,
				CachedInput:            0.0000002,
				Output:                 0.00001,
				LongContextInput:       0.000004,
				LongContextCachedInput: 0.0000004,
				LongContextOutput:      0.000015,
				LongContextThreshold:   272_000,
				ContextWindow:          272_000,
			},
			priority: llmtypes.ModelPricing{
				Input:                  0.000005,
				CachedInput:            0.0000005,
				Output:                 0.000025,
				LongContextInput:       0.00001,
				LongContextCachedInput: 0.000001,
				LongContextOutput:      0.0000375,
				LongContextThreshold:   272_000,
				ContextWindow:          272_000,
			},
		},
		{
			model: "gpt-6-luna",
			standard: llmtypes.ModelPricing{
				Input:                  0.0000001,
				CachedInput:            0.00000001,
				Output:                 0.0000005,
				LongContextInput:       0.0000002,
				LongContextCachedInput: 0.00000002,
				LongContextOutput:      0.00000075,
				LongContextThreshold:   272_000,
				ContextWindow:          272_000,
			},
			priority: llmtypes.ModelPricing{
				Input:                  0.00000025,
				CachedInput:            0.000000025,
				Output:                 0.00000125,
				LongContextInput:       0.0000005,
				LongContextCachedInput: 0.00000005,
				LongContextOutput:      0.000001875,
				LongContextThreshold:   272_000,
				ContextWindow:          272_000,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			for _, tier := range []struct {
				name llmtypes.OpenAIServiceTier
				want llmtypes.ModelPricing
			}{
				{llmtypes.OpenAIServiceTierDefault, tt.standard},
				{llmtypes.OpenAIServiceTierAuto, tt.standard},
				{llmtypes.OpenAIServiceTierScale, tt.standard},
				{llmtypes.OpenAIServiceTierFlex, tt.standard},
				{llmtypes.OpenAIServiceTierPriority, tt.priority},
				{llmtypes.OpenAIServiceTierFast, tt.priority},
			} {
				t.Run(string(tier.name), func(t *testing.T) {
					price, ok := PricingForServiceTier(tier.name)[tt.model]
					require.True(t, ok)
					assert.Equal(t, tier.want, price)
					assert.Equal(t, tier.want, price.ForPromptTokens(271_999))
					assert.Equal(t, tier.want, price.ForPromptTokens(272_000))

					longContext := tier.want
					longContext.Input = tier.want.LongContextInput
					longContext.CachedInput = tier.want.LongContextCachedInput
					longContext.Output = tier.want.LongContextOutput
					assert.Equal(t, longContext, price.ForPromptTokens(272_001))
					assert.Equal(t, longContext, price.ForPromptTokens(1_000_000))
				})
			}
		})
	}
}

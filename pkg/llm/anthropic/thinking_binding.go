package anthropic

import (
	"context"
	stderrors "errors"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/jingkaihe/kodelet/pkg/logger"
)

// Models with preserved thinking can reject earlier thinking whose system prompt,
// tools or messages have since changed, e.g. after a resume on a new date or a reload.
// https://platform.claude.com/docs/en/build-with-claude/preserved-thinking/prefix-checks
const thinkingPrefixMismatchMessage = "bound to a different conversation"

func isThinkingPrefixMismatch(err error) bool {
	var apiErr *anthropic.Error
	if !stderrors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		return false
	}
	return strings.Contains(apiErr.RawJSON(), thinkingPrefixMismatchMessage)
}

// thinkingBlockBindingOptions drops invalid thinking blocks instead of failing,
// once the conversation has hit a prefix mismatch. It requires adaptive thinking.
func (t *Thread) thinkingBlockBindingOptions(thinking anthropic.ThinkingConfigParamUnion) []option.RequestOption {
	if thinking.OfAdaptive == nil || !t.dropMismatchedThinking.Load() {
		return nil
	}
	return []option.RequestOption{
		option.WithHeaderAdd("anthropic-beta", anthropic.AnthropicBetaThinkingBindingControls2026_08_01),
		option.WithJSONSet(
			"thinking.block_binding.prefix_mismatch_behavior",
			string(anthropic.BetaThinkingPrefixMismatchBehaviorDropBlock),
		),
	}
}

// recoverThinkingPrefixMismatch reports whether to retry once with invalid thinking dropped.
func (t *Thread) recoverThinkingPrefixMismatch(
	ctx context.Context,
	thinking anthropic.ThinkingConfigParamUnion,
	err error,
) bool {
	if thinking.OfAdaptive == nil || !isThinkingPrefixMismatch(err) {
		return false
	}
	if !t.dropMismatchedThinking.CompareAndSwap(false, true) {
		return false
	}
	logger.G(ctx).
		WithError(err).
		Warn("thinking prefix mismatch; retrying with invalid thinking blocks dropped")
	return true
}

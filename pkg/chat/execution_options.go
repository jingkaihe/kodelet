package chat

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"reflect"
	"slices"
	"strings"

	conversationservice "github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/llm"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
	"github.com/spf13/viper"
)

// UnmarshalJSON validates the request and its optional policy envelopes.
// Invalid requests leave the receiver untouched.
func (r *ChatRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal(data, &fields); err != nil {
		return errors.Wrap(err, "invalid chat request")
	}
	if fields == nil {
		return errors.New("chat request must be an object")
	}
	if hasNullExecutionOptions(fields) {
		return errors.New("execution options must be an object, not null; omit options to inherit")
	}
	for name, raw := range fields {
		if strings.EqualFold(name, "session") && (name != "session" || raw.Kind() != '{') {
			return errors.New("session must be an object; omit session to inherit")
		}
	}
	type wireRequest ChatRequest
	var value wireRequest
	if err := decodeStrictRequestJSON(data, &value); err != nil {
		return errors.Wrap(err, "invalid chat request")
	}
	*r = ChatRequest(value)
	return nil
}

func decodeStrictRequestJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value)
}

// hasNullExecutionOptions keeps optional execution-options envelopes strict:
// encoding/json bypasses ExecutionOptions.UnmarshalJSON for null pointers and
// matches field names case-insensitively. Omit options to inherit instead.
func hasNullExecutionOptions(fields map[string]json.RawMessage) bool {
	for name, raw := range fields {
		if strings.EqualFold(name, "options") && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return true
		}
	}
	return false
}

// ProfileReasoningEffort defers a combined model/effort selection until the
// model override is resolved. The profile default may not support that effort.
func (r ChatRequest) ProfileReasoningEffort() string {
	if r.Options != nil && r.Options.Model != nil {
		return ""
	}
	return strings.TrimSpace(r.ReasoningEffort)
}

// ResolveExecutionOptions runs before runner opening, extension initialization,
// command expansion, or provider construction. Store reads are side-effect free.
func ResolveExecutionOptions(ctx context.Context, store conversationservice.ConversationStore, req ChatRequest, config llmtypes.Config) (llmtypes.Config, error) {
	var record *conversationservice.GetConversationResponse
	if strings.TrimSpace(req.ConversationID) != "" && (req.Options.HasModelOptions() || req.Profile != "") {
		service, err := conversationServiceFor(store)
		if err != nil {
			return llmtypes.Config{}, err
		}
		record, err = service.GetConversation(ctx, req.ConversationID)
		if err != nil && !errors.Is(err, convtypes.ErrConversationNotFound) {
			return llmtypes.Config{}, err
		}
		if record != nil && req.Profile != "" && NormalizeRequestedProfile(req.Profile) != NormalizeRequestedProfile(config.Profile) {
			return llmtypes.Config{}, errors.New("the model profile cannot be changed for this conversation; start a new conversation to change it")
		}
	}
	previousEffort := config.ReasoningEffort
	if req.Options != nil && req.Options.Model != nil && strings.TrimSpace(req.ReasoningEffort) != "" {
		// ProfileReasoningEffort deferred this choice until the model override.
		config.ReasoningEffort = req.ReasoningEffort
	}
	// The executor has already resolved the full, immutable session, even
	// when this turn omitted it. Intersect before any environment is opened.
	policy := config.EnvironmentOptions()
	tools := req.Session.ToolRestrictions()
	if tools != nil {
		narrowed, err := llmtypes.ApplyEnvironmentOptions(config, tools)
		if err != nil {
			return llmtypes.Config{}, err
		}
		policy = narrowed.EnvironmentOptions()
	}
	config, err := applyExecutionOptions(config, req.Options, record)
	if err != nil {
		return llmtypes.Config{}, err
	}
	// Applying a snapshot clears the creation policy. A change made by the
	// options layer must still satisfy the conversation's live switch policy.
	if record != nil && config.ReasoningEffort != previousEffort &&
		!slices.Contains(ConversationReasoningEffortOptions(ctx, record), config.ReasoningEffort) {
		return llmtypes.Config{}, errors.Errorf("reasoning effort %q is not available for this conversation", config.ReasoningEffort)
	}
	if config.ExtensionProfile || tools != nil {
		restricted, err := llmtypes.ApplyEnvironmentOptions(config, policy)
		if err != nil {
			return llmtypes.Config{}, err
		}
		// Keep the effective model choice for central tool selection. The
		// runner still receives only restrictions via RunnerOptions.
		if config.ExecutionOptions != nil {
			restricted.ExecutionOptions.UseWeakModel = config.ExecutionOptions.UseWeakModel
		}
		return restricted, nil
	}
	return config, nil
}

func applyExecutionOptions(config llmtypes.Config, options *llmtypes.ExecutionOptions, record *conversationservice.GetConversationResponse) (llmtypes.Config, error) {
	if err := options.Validate(); err != nil {
		return llmtypes.Config{}, err
	}
	config = config.Clone()
	config.ExecutionOptions = options.Clone()
	if options == nil {
		return config, nil
	}
	if options.Provider != nil && *options.Provider != config.Provider {
		return llmtypes.Config{}, errors.New("options.provider must match the selected model profile; select another profile to change providers")
	}
	var original *llmtypes.ConversationConfigSnapshot
	if options.HasModelOptions() && record != nil {
		var present bool
		var err error
		original, present, err = conversationservice.ConfigSnapshotFromMetadata(record.Metadata)
		if err != nil {
			return llmtypes.Config{}, err
		}
		if !present {
			return llmtypes.Config{}, errors.New("this older conversation has no saved model settings; start a new conversation to choose different settings")
		}
		// Compare effective snapshot values, including defaults for older
		// optional fields, without trusting the incoming live model config.
		pinned, err := original.Apply(llmtypes.Config{})
		if err != nil {
			return llmtypes.Config{}, err
		}
		original, err = llmtypes.NewConversationConfigSnapshot(pinned)
		if err != nil {
			return llmtypes.Config{}, err
		}
	}
	for _, option := range []struct {
		value  *string
		target *string
	}{{options.Model, &config.Model}, {options.WeakModel, &config.WeakModel}} {
		if option.value == nil {
			continue
		}
		model := strings.TrimSpace(*option.value)
		if alias, ok := config.Aliases[model]; ok {
			model = alias
		}
		*option.target = model
	}
	config.ModelAliasesResolved = true
	for _, option := range []struct {
		value  *int
		target *int
	}{
		{options.MaxTokens, &config.MaxTokens}, {options.WeakModelMaxTokens, &config.WeakModelMaxTokens}, {options.ThinkingBudgetTokens, &config.ThinkingBudgetTokens},
	} {
		if option.value != nil {
			*option.target = *option.value
		}
	}
	if options.ReasoningEffort != nil {
		config.ReasoningEffort = *options.ReasoningEffort
	}
	if err := llmtypes.NormalizeReasoningConfig(&config); err != nil {
		return llmtypes.Config{}, err
	}
	// Persistent mode was validated against the effective model and connection
	// above. Ordinary efforts keep the existing provider-level validation.
	providerEfforts := llmtypes.ReasoningEffortOptions(llmtypes.Config{Provider: config.Provider})
	if config.ReasoningEffort != llmtypes.ReasoningEffortPersistent && !slices.Contains(providerEfforts, config.ReasoningEffort) {
		return llmtypes.Config{}, errors.Errorf("reasoning effort %q is not supported by provider %s", config.ReasoningEffort, config.Provider)
	}
	if options.ThinkingBudgetTokens != nil && config.Provider != "anthropic" {
		return llmtypes.Config{}, errors.New("thinkingBudgetTokens requires the anthropic provider")
	}
	if config.Provider == "anthropic" && config.ThinkingBudgetTokens > 0 && config.MaxTokens > 0 && config.ThinkingBudgetTokens >= config.MaxTokens {
		return llmtypes.Config{}, errors.New("thinkingBudgetTokens must be less than maxTokens")
	}
	if options.UseWeakModel != nil && *options.UseWeakModel && strings.TrimSpace(config.WeakModel) == "" {
		return llmtypes.Config{}, errors.New("useWeakModel requires a configured weak model")
	}
	updated, err := llmtypes.NewConversationConfigSnapshot(config)
	if err != nil {
		return llmtypes.Config{}, err
	}
	if original != nil {
		// Effort may change between turns; config resolution validated it.
		updated.ReasoningEffort = original.ReasoningEffort
		if !reflect.DeepEqual(original, updated) {
			return llmtypes.Config{}, errors.New("model settings cannot be changed for this conversation; start a new conversation to change them")
		}
	}
	return config, nil
}

// ResolveExtensionProfile decodes a self-contained profile, not a session override.
// Provider credentials are resolved at execution time, not during registration.
func ResolveExtensionProfile(profile extensions.Profile, reasoningEffort string) (llmtypes.Config, error) {
	if err := profile.Validate(); err != nil {
		return llmtypes.Config{}, err
	}
	config, err := llm.GetConfigFromProfile(profile.Options)
	if err != nil {
		return llmtypes.Config{}, err
	}
	config.Profile = profile.Name
	config.ExtensionProfile = true
	if _, set := profile.Options["tool_mode"]; set {
		if config.ToolMode != llmtypes.ToolModeFull && config.ToolMode != llmtypes.ToolModePatch {
			return llmtypes.Config{}, errors.New("extension profile tool_mode must be full or patch")
		}
		config.ExtensionToolMode = new(config.ToolMode)
	}
	if strings.TrimSpace(reasoningEffort) != "" {
		config.ReasoningEffort = reasoningEffort
		if err := llmtypes.NormalizeReasoningConfig(&config); err != nil {
			return llmtypes.Config{}, err
		}
	}
	config, err = restrictExtensionProfile(config)
	if err != nil {
		return llmtypes.Config{}, err
	}
	// Code mode is runner-owned. Only a mode the profile sets explicitly travels
	// to the runner, as a codeMode option; otherwise the runner's mode applies.
	if _, set := profile.Options["code_mode"]; set {
		mode := config.CodeMode
		config.ExecutionOptions.CodeMode = &mode
	}
	return config, nil
}

// Host permissions remain independent of isolated model/provider defaults.
func restrictExtensionProfile(config llmtypes.Config) (llmtypes.Config, error) {
	host := llmtypes.Config{
		AllowedTools: viper.GetStringSlice("allowed_tools"),
	}
	if viper.IsSet("skills.enabled") {
		host.Skills = &llmtypes.SkillsConfig{Enabled: viper.GetBool("skills.enabled")}
	}
	if viper.IsSet("extensions.enabled") {
		host.ExtensionSettings = map[string]any{"enabled": viper.GetBool("extensions.enabled")}
	}
	return llmtypes.ApplyEnvironmentOptions(config, host.EnvironmentOptions())
}

func extensionSnapshotBase(ctx context.Context, snapshot *llmtypes.ConversationConfigSnapshot) (llmtypes.Config, error) {
	platform := snapshot.Provider
	switch snapshot.Provider {
	case "openai":
		if snapshot.OpenAI != nil && snapshot.OpenAI.Platform != "" {
			platform = snapshot.OpenAI.Platform
		}
	case "anthropic":
		if snapshot.Anthropic != nil && snapshot.Anthropic.Platform != "" {
			platform = snapshot.Anthropic.Platform
		}
	case "google":
		if snapshot.Google != nil && snapshot.Google.Platform != "" {
			platform = snapshot.Google.Platform
		}
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	if resolve, ok := ctx.Value(profileResolverContextKey{}).(func(string, string) (llmtypes.Config, error)); ok {
		live, err := resolve(snapshot.Profile, "")
		if err != nil {
			return llmtypes.Config{}, errors.Wrapf(err, "cannot resume extension profile %q", snapshot.Profile)
		}
		if live.ExtensionProfile && live.Provider == snapshot.Provider && llm.ProviderPlatform(live, snapshot.Provider) == platform {
			return live.Clone(), nil
		}
	}
	return llmtypes.Config{}, errors.Errorf("extension profile %q is unavailable or its provider changed; initialize its extension on this runner before resuming", snapshot.Profile)
}

func executionMessageOpt(options *llmtypes.ExecutionOptions) llmtypes.MessageOpt {
	opt := llmtypes.MessageOpt{PromptCache: true}
	if options != nil {
		opt.NoToolUse = options.ToolsDisabled()
		if options.MaxTurns != nil {
			opt.MaxTurns = *options.MaxTurns
		}
		if options.UseWeakModel != nil {
			opt.UseWeakModel = *options.UseWeakModel
		}
	}
	return opt
}

package payload

import (
	"encoding/json"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLifecycleFollowUpFieldsAreOptionalAndCompatible(t *testing.T) {
	raw, err := json.Marshal(LifecycleDispatchResult{})
	require.NoError(t, err)
	assert.JSONEq(t, "{}", string(raw))
	raw, err = json.Marshal(LifecycleDispatchResult{FollowUps: []extensions.FollowUpMessage{}})
	require.NoError(t, err)
	assert.JSONEq(t, "{}", string(raw), "the Go runner omits an explicitly empty slice")
	var result LifecycleDispatchResult
	require.NoError(t, json.Unmarshal([]byte("{\"followUpMessages\":[\"legacy\"]}"), &result))
	assert.Nil(t, result.FollowUps)
	assert.Equal(t, []string{"legacy"}, result.FollowUpMessages)
	result.FollowUps = []extensions.FollowUpMessage{{ExtensionID: "mailbox", FollowUp: extensions.FollowUp{Text: "hidden", Visibility: "hidden", Key: "inbox", Revision: 42}}}
	raw, err = json.Marshal(result)
	require.NoError(t, err)
	var restored LifecycleDispatchResult
	require.NoError(t, json.Unmarshal(raw, &restored))
	assert.Equal(t, result, restored)
}

func TestTurnEndSubscriptionHintIsOptionalAndDigestNeutral(t *testing.T) {
	legacy := Manifest{}
	digest, err := ComputeManifestDigest(legacy)
	require.NoError(t, err)
	for _, subscribed := range []*bool{nil, new(false), new(true)} {
		manifest := legacy
		manifest.TurnEndSubscribed = subscribed
		raw, err := json.Marshal(manifest)
		require.NoError(t, err)
		var restored Manifest
		require.NoError(t, json.Unmarshal(raw, &restored))
		assert.Equal(t, subscribed, restored.TurnEndSubscribed)
		if subscribed == nil {
			assert.NotContains(t, string(raw), "turnEndSubscribed")
		}
		actual, err := ComputeManifestDigest(restored)
		require.NoError(t, err)
		assert.Equal(t, digest, actual, "old decoders dropping this hint must still verify the digest")
		assert.Equal(t, subscribed, restored.TurnEndSubscribed, "hashing must not mutate the manifest")
	}
}

func TestScriptSupportIsDigestNeutral(t *testing.T) {
	digest, err := ComputeManifestDigest(Manifest{})
	require.NoError(t, err)
	manifest := Manifest{ToolHooks: &ToolHooks{Subscribed: true}, Capabilities: EnvironmentCapabilities{ScriptToolCalls: true}}
	actual, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.Equal(t, digest, actual, "older daemons drop these fields and must still verify the digest")
	assert.NotNil(t, manifest.ToolHooks, "hashing must not mutate the manifest")
}

func TestManifestProfilesWireCompatibilityAndDigest(t *testing.T) {
	data, err := json.Marshal(Manifest{})
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &fields))
	assert.NotContains(t, fields, "profiles")
	var legacy Manifest
	require.NoError(t, json.Unmarshal([]byte(`{}`), &legacy))
	assert.Nil(t, legacy.Profiles)

	manifest := Manifest{Profiles: []extensions.Profile{
		{
			Name: "code-search", ExtensionID: "search-extension", Hidden: true,
			Options: llmtypes.ProfileConfig{
				"provider": "openai", "model": "gpt-5.6-luna", "reasoning_effort": "none",
				"openai": map[string]any{"future": []any{false, nil}},
				"future": map[string]any{"enabled": false},
			},
		},
		{
			Name: "review", ExtensionID: "review-extension",
			Options: llmtypes.ProfileConfig{
				"provider": "anthropic", "model": "claude-sonnet-4-6",
				"anthropic":            map[string]any{"platform": "anthropic"},
				"anthropic_api_access": "subscription",
			},
		},
	}}
	data, err = json.Marshal(manifest)
	require.NoError(t, err)
	var restored Manifest
	require.NoError(t, json.Unmarshal(data, &restored))
	assert.Equal(t, manifest, restored)
	for name, change := range map[string]func(*Manifest){
		"removed":    func(m *Manifest) { m.Profiles = nil },
		"name":       func(m *Manifest) { m.Profiles[0].Name = "other" },
		"source":     func(m *Manifest) { m.Profiles[0].ExtensionID = "other-source" },
		"visibility": func(m *Manifest) { m.Profiles[0].Hidden = false },
		"model":      func(m *Manifest) { m.Profiles[0].Options["model"] = "other" },
		"reasoning":  func(m *Manifest) { m.Profiles[0].Options["reasoning_effort"] = "high" },
		"openai":     func(m *Manifest) { m.Profiles[0].Options["openai"].(map[string]any)["future"].([]any)[0] = true },
		"anthropic":  func(m *Manifest) { m.Profiles[1].Options["anthropic"].(map[string]any)["platform"] = "copilot" },
		"future":     func(m *Manifest) { m.Profiles[0].Options["future"].(map[string]any)["enabled"] = true },
		"subscription": func(m *Manifest) {
			m.Profiles[1].Options["anthropic_api_access"] = "api-key"
		},
	} {
		t.Run(name, func(t *testing.T) {
			var changed Manifest
			require.NoError(t, json.Unmarshal(data, &changed))
			change(&changed)
			for _, compute := range []func(Manifest) (string, error){ComputeManifestDigest, ComputeDiscoveryDigest} {
				original, err := compute(manifest)
				require.NoError(t, err)
				modified, err := compute(changed)
				require.NoError(t, err)
				assert.NotEqual(t, original, modified)
			}
			assert.Equal(t, restored, manifest, "hashing must not mutate profiles")
		})
	}
}

func TestManifestDigestPinsSessionExtensionsWithoutTools(t *testing.T) {
	manifest := Manifest{SessionExtensionIDs: []string{"inline-1"}}
	digest, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	manifest.RunID = "another-run"
	reattached, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.Equal(t, digest, reattached)
	manifest.SessionExtensionIDs = nil
	withoutCallbacks, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.NotEqual(t, digest, withoutCallbacks)
}

func TestComputeManifestDigestIgnoresExistingDigest(t *testing.T) {
	manifest := Manifest{
		ProtocolVersion:     protocol.Version,
		RunnerID:            "runner-one",
		RunID:               "run-one",
		Generation:          1,
		ExtensionGeneration: 1,
		Tools: []ToolDefinition{{
			Name:        "bash",
			Description: "execute a command",
			InputSchema: map[string]any{"type": "object"},
			Placement:   "environment",
		}},
	}

	first, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	manifest.Digest = "stale"
	manifest.RunnerID = "runner-two"
	manifest.RunID = "run-two"
	manifest.Generation = 2
	manifest.EnvironmentRevision = 2
	manifest.Capabilities.EnvironmentReload = true
	manifest.ExtensionGeneration = 99
	second, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, first)
}

func TestExtensionCountWireCompatibilityAndDigestStability(t *testing.T) {
	for _, test := range []struct {
		name  string
		wire  string
		count *int
	}{
		{name: "legacy unknown", wire: `{}`},
		{name: "known zero", wire: `{"extensionCount":0}`, count: new(0)},
		{name: "initialized", wire: `{"extensionCount":3}`, count: new(3)},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest := Manifest{WorkingDirectory: "/workspace", Tools: []ToolDefinition{{Name: "file_read"}}}
			fullDigest, err := ComputeManifestDigest(manifest)
			require.NoError(t, err)
			discoveryDigest, err := ComputeDiscoveryDigest(manifest)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal([]byte(test.wire), &manifest))
			withCount, err := ComputeManifestDigest(manifest)
			require.NoError(t, err)
			assert.Equal(t, fullDigest, withCount)
			withCount, err = ComputeDiscoveryDigest(manifest)
			require.NoError(t, err)
			assert.Equal(t, discoveryDigest, withCount)
			assert.Equal(t, test.count, manifest.ExtensionCount, "hashing must not mutate advisory metadata")

			var discovery protocol.WorkspaceDiscoverResult
			require.NoError(t, json.Unmarshal([]byte(test.wire), &discovery))
			assert.Equal(t, test.count, discovery.ExtensionCount)
			for _, value := range []any{manifest, discovery} {
				data, err := json.Marshal(value)
				require.NoError(t, err)
				var fields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(data, &fields))
				if test.count == nil {
					assert.NotContains(t, fields, "extensionCount")
				} else {
					require.Contains(t, fields, "extensionCount", "known zero must survive the wire round trip")
					var count int
					require.NoError(t, json.Unmarshal(fields["extensionCount"], &count))
					assert.Equal(t, *test.count, count)
				}
			}
		})
	}
}

func TestShortcutManifestDigestIgnoresGenerationWithoutMutatingSnapshot(t *testing.T) {
	manifest := Manifest{Shortcuts: []protocol.ShortcutDescriptor{{Key: "ctrl+r", ExtensionID: "review", Generation: 11}}}
	digest, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.Equal(t, uint64(11), manifest.Shortcuts[0].Generation)
	manifest.Shortcuts[0].Generation++
	reopened, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.Equal(t, digest, reopened, "isolated probe and lease processes share a stable registration digest")
	manifest.Shortcuts[0].ExtensionID = "replacement"
	replacement, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.NotEqual(t, digest, replacement, "same key from another extension is not the same registration")
}

func TestComputeManifestDigestIgnoresRunIdentityAndDetectsContentChanges(t *testing.T) {
	manifest := Manifest{
		ProtocolVersion:  1,
		RunnerID:         "runner-one",
		RunID:            "run-one",
		Generation:       3,
		Digest:           "sha256:previous",
		WorkingDirectory: "/work/project",
		ContextFiles:     []ContextFile{{Path: "AGENTS.md", Content: "rules", Digest: "sha256:rules"}},
		Tools:            []ToolDefinition{{Name: "file_read", Description: "Read files", InputSchema: map[string]any{"type": "object"}, Placement: "environment"}},
		Config: EnvironmentConfig{
			SystemInformation: &llmtypes.SystemInformation{
				IsGitRepo: true,
				Platform:  "darwin",
				OSVersion: "macOS 26.0",
				Date:      "2026-08-09",
			},
		},
		ExtensionGeneration: 9,
		Capabilities:        EnvironmentCapabilities{ToolUpdates: true, Commands: true},
	}

	digest, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, digest)

	identityChange := manifest
	identityChange.RunnerID = "runner-two"
	identityChange.RunID = "run-two"
	identityChange.Generation = 10
	identityChange.Digest = "sha256:other"
	identityChange.ExtensionGeneration = 42
	identityDigest, err := ComputeManifestDigest(identityChange)
	require.NoError(t, err)
	assert.Equal(t, digest, identityDigest)

	contentChange := manifest
	contentChange.ContextFiles = []ContextFile{{Path: "AGENTS.md", Content: "new rules", Digest: "sha256:new-rules"}}
	contentDigest, err := ComputeManifestDigest(contentChange)
	require.NoError(t, err)
	assert.NotEqual(t, digest, contentDigest)

	systemChange := manifest
	systemChange.Config.SystemInformation = manifest.Config.SystemInformation.Clone()
	systemChange.Config.SystemInformation.Platform = "linux"
	systemDigest, err := ComputeManifestDigest(systemChange)
	require.NoError(t, err)
	assert.Equal(t, digest, systemDigest)
}

func TestComputeManifestDigestReportsUnserializableManifest(t *testing.T) {
	_, err := ComputeManifestDigest(Manifest{Tools: []ToolDefinition{{
		Name:        "invalid",
		InputSchema: map[string]any{"callback": func() {}},
	}}})

	require.ErrorContains(t, err, "failed to encode runner manifest")
}

func TestDiscoveryDigestIgnoresToolAvailabilityButPinsPolicyAndRegistrations(t *testing.T) {
	manifest := Manifest{
		WorkingDirectory: "/workspace",
		Config:           EnvironmentConfig{Options: &llmtypes.ExecutionOptions{NoSkills: new(true)}},
		Shortcuts:        []protocol.ShortcutDescriptor{{Key: "ctrl+alt+r", ExtensionID: "dictate", Description: "Start dictation", Generation: 1}},
		Tools:            []ToolDefinition{{Name: "view_image", Description: "Model-specific image tool"}},
	}
	digest, err := ComputeDiscoveryDigest(manifest)
	require.NoError(t, err)
	fullDigest, err := ComputeManifestDigest(manifest)
	require.NoError(t, err)
	execution := manifest
	execution.EnvironmentRevision = 1
	execution.Capabilities.EnvironmentReload = true
	execution.Tools = []ToolDefinition{{Name: "view_image", Description: "Original detail supported"}, {Name: "spawn_agent"}}
	execution.Shortcuts = []protocol.ShortcutDescriptor{{Key: "ctrl+alt+r", ExtensionID: "dictate", Description: "Start dictation", Generation: 2}}
	executionDigest, err := ComputeDiscoveryDigest(execution)
	require.NoError(t, err)
	assert.Equal(t, digest, executionDigest)
	executionFullDigest, err := ComputeManifestDigest(execution)
	require.NoError(t, err)
	assert.NotEqual(t, fullDigest, executionFullDigest)
	require.Len(t, manifest.Tools, 1, "computing the discovery digest must not mutate the snapshot")
	assert.Equal(t, uint64(1), manifest.Shortcuts[0].Generation)

	for name, change := range map[string]func(*Manifest){
		"working directory": func(m *Manifest) { m.WorkingDirectory = "/other" },
		"tool permissions": func(m *Manifest) {
			m.Config.Options = &llmtypes.ExecutionOptions{NoSkills: new(true), AllowedTools: &[]string{}}
		},
		"disabled extensions": func(m *Manifest) {
			m.Config.Options = &llmtypes.ExecutionOptions{NoSkills: new(true), NoExtensions: new(true)}
		},
		"disabled tools": func(m *Manifest) {
			m.Config.Options = &llmtypes.ExecutionOptions{NoSkills: new(true), NoTools: new(true)}
		},
		"skills": func(m *Manifest) { m.Config.Options = &llmtypes.ExecutionOptions{} },
		"shortcut owner": func(m *Manifest) {
			m.Shortcuts = []protocol.ShortcutDescriptor{{Key: "ctrl+alt+r", ExtensionID: "replacement", Description: "Start dictation"}}
		},
		"shortcut key": func(m *Manifest) {
			m.Shortcuts = []protocol.ShortcutDescriptor{{Key: "ctrl+r", ExtensionID: "dictate", Description: "Start dictation"}}
		},
		"shortcut description": func(m *Manifest) {
			m.Shortcuts = []protocol.ShortcutDescriptor{{Key: "ctrl+alt+r", ExtensionID: "dictate", Description: "Changed action"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			changed := manifest
			change(&changed)
			changedDigest, err := ComputeDiscoveryDigest(changed)
			require.NoError(t, err)
			assert.NotEqual(t, digest, changedDigest)
		})
	}
}

package tui

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteModelPickerRefreshesDiscoveryAndClearsStaleResources(t *testing.T) {
	for _, confirm := range []string{"enter", "ctrl+t", "click", "command"} {
		t.Run(confirm, func(t *testing.T) {
			runner := &remoteShortcutRunner{discovery: protocol.WorkspaceDiscoverResult{
				Commands:  []slashcommands.Command{{Name: "old-profile-command"}},
				Shortcuts: []protocol.ShortcutDescriptor{{Key: "ctrl+r", ExtensionID: "old", Generation: 1}}, Digest: "old-digest",
			}}
			m := newModel(t.Context(), Config{
				Remote: true, Runner: runner, CWD: "/runner/project",
				Profile: "default", ProfileOptions: []string{"default", "work"},
				ProfileSettings: map[string]ProfileSettings{
					"default": {Model: "default-model"},
					"work":    {Model: "work-model", ModelOptions: []string{"work-other"}},
				},
			})
			t.Cleanup(m.cancel)
			m.width, m.height = 80, 24
			m.resize()
			updated, _ := m.Update(m.loadRemoteSlashCommands(m.conversationState)())
			m = updated.(model)
			m.textarea.SetValue("/old-profile-command")
			m.slashCommandIndex = 0
			m.slashCommandErr = errors.New("old discovery failure")
			assert.True(t, m.slashCommandSuggestionsOpen())
			require.NotEmpty(t, m.extensionShortcuts)
			staleDiscovery := m.loadRemoteSlashCommands(m.conversationState)

			updated, cmd := m.Update(keyPressWithMod('t', tea.ModCtrl))
			m = updated.(model)
			require.Nil(t, cmd)
			require.True(t, m.modelPickerOpen)
			m.modelPickerQuery = "work/work-other"
			m.resize()
			var input tea.Msg
			switch confirm {
			case "enter":
				input = keyPress(tea.KeyEnter)
			case "ctrl+t":
				input = keyPressWithMod('t', tea.ModCtrl)
			case "click":
				input = tea.MouseClickMsg{Button: tea.MouseLeft, X: tuiLeftMargin, Y: m.viewport.Height() + 1}
			}
			if confirm == "command" {
				cmd = m.handleModelCommand("work/work-other")
			} else {
				updated, cmd = m.Update(input)
				m = updated.(model)
			}
			require.NotNil(t, cmd, "every profile confirmation path must schedule discovery")
			assert.Equal(t, "work", m.profile)
			assert.Equal(t, "work-other", m.selectedModel, "selection must not revert to the new profile's default model")
			assert.False(t, m.modelPickerOpen)
			assert.Equal(t, withTUIBuiltInSlashCommands(nil), m.slashCommands)
			assert.Empty(t, m.extensionShortcuts)
			assert.Empty(t, m.shortcutDigest)
			assert.NoError(t, m.slashCommandErr)
			assert.Equal(t, -1, m.slashCommandIndex)
			assert.False(t, m.slashCommandSuggestionsOpen())
			assert.Equal(t, "/old-profile-command", m.textarea.Value(), "profile selection must preserve the draft")

			staleMessage := staleDiscovery().(slashCommandsMsg)
			assert.Equal(t, "default", staleMessage.profile, "discovery must capture its target before the profile changes")
			updated, next := m.Update(staleMessage)
			m = updated.(model)
			assert.Nil(t, next)
			assert.Equal(t, withTUIBuiltInSlashCommands(nil), m.slashCommands)
			assert.Empty(t, m.extensionShortcuts)
			assert.Empty(t, m.shortcutDigest)
			staleMessage.err = errors.New("late failure from old profile")
			updated, _ = m.Update(staleMessage)
			m = updated.(model)
			assert.NoError(t, m.slashCommandErr)

			runner.discovery.Commands = []slashcommands.Command{{Name: "work-command"}}
			runner.discovery.Shortcuts = []protocol.ShortcutDescriptor{{Key: "ctrl+r", ExtensionID: "work", Generation: 2}}
			runner.discovery.Digest = "work-digest"
			updated, next = m.Update(cmd())
			m = updated.(model)
			assert.Nil(t, next, "remote discovery must not start local extension discovery")
			assert.Equal(t, "work", runner.target.Profile)
			assert.Contains(t, slashCommandNames(m.slashCommands), "work-command")
			require.Len(t, m.extensionShortcuts, 1)
			assert.Equal(t, "work", m.extensionShortcuts[0].ExtensionID)
			assert.Equal(t, "work-digest", m.shortcutDigest)
			updated, _ = m.Update(staleMessage)
			m = updated.(model)
			assert.Contains(t, slashCommandNames(m.slashCommands), "work-command")
			assert.Equal(t, "work-digest", m.shortcutDigest)
			assert.NoError(t, m.slashCommandErr, "late failures must not overwrite fresh discovery")

			cmd = m.handleModelCommand("default/default-model")
			require.NotNil(t, cmd)
			assert.Empty(t, m.extensionShortcuts)
			assert.Empty(t, m.shortcutDigest)
			message := cmd().(slashCommandsMsg)
			assert.Equal(t, "default", message.profile)
			assert.Equal(t, "default", runner.target.Profile, "explicit default must not be dropped")
			assert.Empty(t, runner.req.Message, "profile switching must not submit a model turn")
		})
	}
}

func TestModelPickerPreservesResourcesWithoutProfileChange(t *testing.T) {
	m := newModel(t.Context(), Config{Runner: &remoteDiscoveryRunner{}, Profile: "default"})
	t.Cleanup(m.cancel)
	m.slashCommands = []slashcommands.Command{{Name: "keep-command"}}
	m.extensionShortcuts = []extensions.Shortcut{{Key: "ctrl+r", ExtensionID: "keep"}}
	m.shortcutDigest = "keep-digest"

	assert.Nil(t, m.selectModelOption(modelOption{profile: "default", model: "picked-model"}))
	assert.Equal(t, []string{"keep-command"}, slashCommandNames(m.slashCommands))
	assert.Len(t, m.extensionShortcuts, 1)
	assert.Equal(t, "keep-digest", m.shortcutDigest)
}

func TestRemoteProfileOptionsDoNotInventNames(t *testing.T) {
	for _, test := range []struct {
		name    string
		profile string
		options []string
		want    []string
	}{
		{name: "missing names"},
		{name: "named profiles", profile: "deep", options: []string{"flair", "deep"}, want: []string{"flair", "deep"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newModel(t.Context(), Config{Remote: true, Profile: test.profile, ProfileOptions: test.options})
			t.Cleanup(m.cancel)
			assert.Equal(t, test.profile, m.profile)
			assert.Equal(t, test.want, append([]string(nil), m.profileOptions...))
		})
	}
}

func TestProfileOptionsKeepExplicitOrSavedSelectionMissingFromCatalog(t *testing.T) {
	options := []string{"visible-search", "work"}
	for _, conversationID := range []string{"", "saved-conversation"} {
		t.Run("conversation="+conversationID, func(t *testing.T) {
			m := newModel(t.Context(), Config{
				Remote: true, ConversationID: conversationID,
				Profile: "hidden-search", ProfileOptions: options,
			})
			t.Cleanup(m.cancel)
			assert.Equal(t, "hidden-search", m.profile)
			assert.Equal(t, "hidden-search", m.profileOptions[m.profileIndex])
			assert.Equal(t, "hidden-search", m.conversationRequest(m.conversationState).Profile)
			assert.Equal(t, conversationID == "", m.canChangeModel())
		})
	}
}

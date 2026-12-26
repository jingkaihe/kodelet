package projects

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettingsNormalize(t *testing.T) {
	settings, err := Settings{Name: "  Webshop ", RunnerID: " mac ", CWD: " /src/webshop "}.Normalize()
	require.NoError(t, err)
	assert.Equal(t, Settings{Name: "Webshop", RunnerID: "mac", CWD: "/src/webshop"}, settings)

	for name, test := range map[string]struct {
		settings Settings
		want     string
	}{
		"no name":               {Settings{Name: "  "}, "needs a name"},
		"long name":             {Settings{Name: strings.Repeat("é", maxNameLength+1)}, "at most 100 characters"},
		"control character":     {Settings{Name: "web\nshop"}, "control characters"},
		"folder but no runner":  {Settings{Name: "Webshop", CWD: "/src"}, "choose a runner"},
		"profile but no runner": {Settings{Name: "Webshop", EnvironmentProfile: "gpu"}, "choose a runner"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := test.settings.Normalize()
			assert.ErrorContains(t, err, test.want)
		})
	}
	_, err = Settings{Name: strings.Repeat("é", maxNameLength)}.Normalize()
	assert.NoError(t, err)
}

func TestUpdateRequestApply(t *testing.T) {
	current := Settings{Name: "Webshop", RunnerID: "mac", CWD: "/src", Profile: "work", EnvironmentProfile: "gpu"}

	assert.Equal(t, current, UpdateRequest{}.Apply(current))
	assert.Equal(t, current, UpdateRequest{RunnerID: new("mac")}.Apply(current))

	renamed := current
	renamed.Name, renamed.Profile = "Shop", ""
	assert.Equal(t, renamed, UpdateRequest{Name: new("Shop"), Profile: new("")}.Apply(current))

	assert.Equal(t, Settings{Name: "Webshop", RunnerID: "linux", Profile: "work"},
		UpdateRequest{RunnerID: new("linux")}.Apply(current),
		"another runner drops the folder and environment profile")
	assert.Equal(t, Settings{Name: "Webshop", RunnerID: "linux", CWD: "/home/me/src", Profile: "work"},
		UpdateRequest{RunnerID: new("linux"), CWD: new("/home/me/src")}.Apply(current))
}

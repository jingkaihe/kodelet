package controlplane

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebThemes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", root)
	server := &Server{router: mux.NewRouter(), config: &ServerConfig{AuthToken: "test-token"}}
	server.setupRoutes()
	list := func(authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/web-themes", nil)
		if authenticated {
			req.Header.Set("Authorization", "Bearer test-token")
		}
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, req)
		return response
	}
	assert.Equal(t, http.StatusUnauthorized, list(false).Code)
	assert.JSONEq(t, `{"themes":[]}`, list(true).Body.String())

	dir := filepath.Join(root, "web-themes")
	require.NoError(t, os.Mkdir(dir, 0o700))
	for file, data := range map[string]string{
		"forest.yaml": `base: gruvbox-dark
colors: { background: "#1b2420", accent: "#7fb069" }
fonts: { body: Inter }`,
		"forest.yml":         "base: kodelet",
		"frost.yml":          "base: kodelet-classic\nlabel: Winter sky",
		"system.yaml":        "base: kodelet",
		"kodelet.yaml":       "base: kodelet",
		"other.theme":        "base: kodelet",
		"invalid.yaml":       "base: forest",
		"unknown.yaml":       "base: kodelet\nscripts: []",
		"unknown-color.yaml": "base: kodelet\ncolors: { bad: '#ffffff' }",
		"invalid-color.yaml": "base: kodelet\ncolors: { background: 'url(https://example.com)' }",
		"invalid-font.yaml":  "base: kodelet\nfonts: { mono: 'a; color: red' }",
		"multiple.yaml":      "base: kodelet\n---\nbase: kodelet",
		"big.yaml":           "base: kodelet\n#" + strings.Repeat("a", 16<<10),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(data), 0o600))
	}
	require.NoError(t, os.Symlink("forest.yaml", filepath.Join(dir, "linked.yaml")))
	response := list(true)
	require.Equal(t, http.StatusOK, response.Code)
	assert.JSONEq(t, `{"themes":[
        {"id":"forest","label":"Forest","base":"gruvbox-dark","colors":{"background":"#1b2420","accent":"#7fb069"},"fonts":{"body":"Inter"}},
        {"id":"frost","label":"Winter sky","base":"kodelet-classic"}
    ]}`, response.Body.String())
	require.NoError(t, os.Remove(filepath.Join(dir, "forest.yaml")))
	assert.Contains(t, list(true).Body.String(), `"id":"forest","label":"Forest","base":"kodelet"`)
}

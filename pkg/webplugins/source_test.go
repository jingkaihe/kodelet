package webplugins

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteSourceLeavesOutTests(t *testing.T) {
	source := fstest.MapFS{
		"ui/api.ts":              {Data: []byte("new")},
		"ui/api.test.ts":         {Data: []byte("test")},
		"ui/Dialog.stories.tsx":  {Data: []byte("story")},
		"ui/styles/composer.css": {Data: []byte("css")},
	}
	dir := filepath.Join(t.TempDir(), "source")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ui"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ui", "api.ts"), []byte("an older version"), 0o600))
	require.NoError(t, WriteSource(source, dir))
	data, err := os.ReadFile(filepath.Join(dir, "ui", "api.ts"))
	require.NoError(t, err)
	assert.Equal(t, "new", string(data))
	assert.FileExists(t, filepath.Join(dir, "ui", "styles", "composer.css"))
	assert.NoFileExists(t, filepath.Join(dir, "ui", "api.test.ts"))
	assert.NoFileExists(t, filepath.Join(dir, "ui", "Dialog.stories.tsx"))
}

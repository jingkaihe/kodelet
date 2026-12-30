package webplugins

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sourceManifest  = `{"name":"budget","apiVersion":1,"build":{"index":"index.jsx"}}`
	serviceManifest = `{"name":"budget","apiVersion":1,"build":{"index":"index.jsx","server":"server.js"},"service":{"transport":"stdio","command":"node","args":["server.mjs"]}}`
)

func writePlugin(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	return dir
}

// prepare builds the plugin in a folder, and returns what the build tools printed.
func prepare(t *testing.T, dir string) (*Package, string, error) {
	t.Helper()
	plugin, err := ReadDirectory(dir)
	require.NoError(t, err)
	var out bytes.Buffer
	err = plugin.Prepare(t.Context(), &out)
	return plugin, out.String(), err
}

// fakeBuildTools makes these the only programs on PATH. Each prints its arguments
// and the files around it, and writes what esbuild would. It returns a file that
// records what they printed.
func fakeBuildTools(t *testing.T, names ...string) string {
	t.Helper()
	bin := t.TempDir()
	const script = `#!/bin/sh
echo "${0##*/} $* | $(/bin/ls | /usr/bin/tr '\n' ' ')" | /usr/bin/tee -a "${0%/*}/log"
[ -z "$FAIL" ] || exit 1
for arg; do
  case "$arg" in
    --outfile=*) echo "// built" > "${arg#--outfile=}" ;;
    --metafile=*) echo '{"inputs":{}}' > "${arg#--metafile=}" ;;
  esac
done
`
	for _, name := range names {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755))
	}
	t.Setenv("PATH", bin)
	return filepath.Join(bin, "log")
}

// useEsbuild makes Bun run the esbuild in this checkout, without a network.
func useEsbuild(t *testing.T) {
	t.Helper()
	esbuild, err := filepath.Abs("../../sdk/typescript/node_modules/.bin/esbuild")
	require.NoError(t, err)
	if _, err := os.Stat(esbuild); err != nil {
		t.Skip("install the TypeScript SDK's packages to run this test")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nshift 4\nexec '" + esbuild + "' \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "bun"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestWebPluginBuildManifest(t *testing.T) {
	plugin, err := ReadDirectory(writePlugin(t, map[string]string{
		"plugin.json": serviceManifest, "index.jsx": "// UI", "server.js": "// service",
	}))
	require.NoError(t, err)
	plugin.Approve()
	assert.Error(t, plugin.validate(), "source code must be bundled before it is uploaded")

	const build = `{"index":"index.jsx"}`
	for _, manifest := range []string{
		strings.Replace(sourceManifest, build, "null", 1),
		strings.Replace(sourceManifest, build, `"npm run build"`, 1),
		strings.Replace(sourceManifest, build, "{}", 1),
		strings.Replace(sourceManifest, build, `{"index":"missing.js"}`, 1),
		strings.Replace(sourceManifest, build, `{"index":"../index.jsx"}`, 1),
		strings.Replace(sourceManifest, build, `{"index":"link.js"}`, 1),
		strings.Replace(sourceManifest, build, `{"index":"index.jsx","server":"index.jsx"}`, 1),
		strings.Replace(serviceManifest, `,"server":"server.js"`, "", 1),
	} {
		dir := writePlugin(t, map[string]string{"plugin.json": manifest, "index.jsx": "// UI"})
		require.NoError(t, os.Symlink("index.jsx", filepath.Join(dir, "link.js")))
		_, err := ReadDirectory(dir)
		assert.Error(t, err, manifest)
	}
}

func TestWebPluginWithoutBuildIsUploadedAsItIs(t *testing.T) {
	fakeBuildTools(t, "bun")
	for source, warn := range map[string]bool{
		"// built already":                         false,
		"import {\n  one,\n} from './a.js'":        true,
		"export { one } from \"../a.js\";":         true,
		"const help = \"import a from './a.js'\";": false,
	} {
		plugin, out, err := prepare(t, writePlugin(t, map[string]string{
			"plugin.json": `{"name":"budget","apiVersion":1}`, "index.js": source, "package-lock.json": "{}",
		}))
		require.NoError(t, err)
		assert.Equal(t, source, string(plugin.Bundle))
		assert.Empty(t, out)
		assert.Equal(t, warn, plugin.Warning() != "", source)
	}
}

func TestWebPluginBuildTools(t *testing.T) {
	dir := writePlugin(t, map[string]string{
		"plugin.json": serviceManifest, "index.jsx": "// UI", "server.js": "// service",
		"package-lock.json": `{"packages":{"":{}}}`,
		// These may not reach the package manager.
		".npmrc": "", "bunfig.toml": "", "Bun.lock": "", "npm-shrinkwrap.json": "", "node_modules/a/index.js": "",
	})
	for _, test := range []struct {
		installed        []string
		install, esbuild string
	}{
		{[]string{"bun", "npm", "npx"}, "bun install --frozen-lockfile --ignore-scripts", "bun x --silent --bun esbuild@"},
		{[]string{"npm", "npx"}, "npm ci --ignore-scripts --no-audit --no-fund", "npx --yes esbuild@"},
	} {
		log := fakeBuildTools(t, test.installed...)
		plugin, out, err := prepare(t, dir)
		require.NoError(t, err)
		plugin.Approve()
		assert.NoError(t, plugin.validate())
		ran, err := os.ReadFile(log)
		require.NoError(t, err)
		lines := strings.Split(string(ran), "\n")
		require.Len(t, lines, 4, string(ran))
		assert.Equal(t, test.install+" | index.jsx package-lock.json plugin.json server.js ", lines[0])
		// npx prefers a package from the folder it runs in, so that has only the source.
		assert.Regexp(t, "^"+test.esbuild+`.* source/index\.jsx .*\| source $`, lines[1])
		assert.Regexp(t, "^"+test.esbuild+`.* source/server\.js .*--platform=node`, lines[2])
		assert.NotContains(t, out, test.install, "installing packages is quiet unless it fails")
	}
	t.Setenv("FAIL", "1")
	_, out, err := prepare(t, dir)
	assert.ErrorContains(t, err, "could not build budget: npm")
	assert.Contains(t, out, "npm ci")
	fakeBuildTools(t)
	_, _, err = prepare(t, dir)
	assert.ErrorContains(t, err, "could not build budget: it needs Bun or Node.js")
}

func TestWebPluginLockfile(t *testing.T) {
	for lock, ok := range map[string]bool{
		`{"packages":{"":{},"node_modules/a":{"resolved":"https://example.test/a.tgz"},"node_modules/a/node_modules/b":{"inBundle":true}}}`: true,
		`{"lockfileVersion":1,"dependencies":{}}`:                                             false,
		`{"packages":{"node_modules/a":{"resolved":"../private","link":true}}}`:               false,
		`{"packages":{"node_modules/a":{"resolved":"https://../../../private","link":true}}}`: false,
		`{"packages":{"node_modules/a":{"resolved":"../private","inBundle":true}}}`:           false,
		`{"packages":{"node_modules/a":{"resolved":"file:/private.tgz"}}}`:                    false,
		`{"packages":{"node_modules/a":{"resolved":"http://example.test/a.tgz"}}}`:            false,
	} {
		assert.Equal(t, ok, checkLockfile([]byte(lock)) == nil, lock)
	}
}

func TestWebPluginBundle(t *testing.T) {
	useEsbuild(t)
	plugin, out, err := prepare(t, writePlugin(t, map[string]string{
		"plugin.json":   serviceManifest,
		"index.jsx":     "import css from './look.css';\nimport art from './art.webp';\nimport { label } from './label.ts';\nexport default ({ React }) => <img alt={label} src={art} title={css} />;",
		"look.css":      ".a { background: url(./missing.png) }",
		"art.webp":      "picture",
		"label.ts":      "export const label: string = 'Budget';",
		"server.js":     "import { basename } from 'node:path';\nconsole.log(basename('/a/service'));",
		"tsconfig.json": `{"compilerOptions":{"jsx":"react-jsx"}}`,
	}))
	require.NoError(t, err, out)
	for _, want := range []string{"React.createElement", "data:image/webp,picture", "url(./missing.png)", "Budget"} {
		assert.Contains(t, string(plugin.Bundle), want)
	}
	assert.Contains(t, string(plugin.Server), `from "node:path"`)
}

func TestWebPluginCSSModules(t *testing.T) {
	useEsbuild(t)
	build := func(name, index string) (string, error) {
		plugin, out, err := prepare(t, writePlugin(t, map[string]string{
			"plugin.json":            strings.Replace(sourceManifest, "budget", name, 1),
			"index.jsx":              index,
			"theme.css":              ".chat-main-panel { color: pink }",
			"panel.module.css":       ".card { background: url(./art.svg); composes: base from './parts/panel.module.css' }\n:global(.chat-prose) .card { margin: 0 }",
			"parts/panel.module.css": ".base { padding: 0 }\n.card { color: green }",
			"art.svg":                "<svg/>",
		}))
		if err != nil {
			return "", err
		}
		assert.Empty(t, out)
		return string(plugin.Bundle), nil
	}
	const index = "import styles from './panel.module.css';\nexport default ({ React }) => <p className={styles.card} />;"
	bundle, err := build("budget", index)
	require.NoError(t, err)
	class := regexp.MustCompile(`budget_[0-9a-f]{6}_panel_card`).FindString(bundle)
	require.NotEmpty(t, class, bundle)
	styles := bundle[strings.Index(bundle, "var kodelet_styles = "):]
	assert.Contains(t, styles, "."+class+" {")
	assert.Contains(t, styles, ".chat-prose ."+class)
	assert.Contains(t, styles, "data:image/svg+xml")
	assert.Contains(t, styles, "export { kodelet_styles as css };")
	assert.Regexp(t, `"budget_\w+_panel_base budget_\w+_panel_card"`, bundle)

	// These would share names if the plugin's name alone came before the file's.
	other, err := build("budget-panel", index)
	require.NoError(t, err)
	assert.NotContains(t, other, class)

	plain, err := build("budget", "import css from './theme.css';\nexport { css };\nexport default () => {};")
	require.NoError(t, err)
	assert.Contains(t, plain, ".chat-main-panel")
	assert.NotContains(t, plain, "kodelet_styles")
	_, err = build("budget", "export { default as css } from './theme.css';\n"+index)
	require.ErrorContains(t, err, "index.jsx exports css and also imports a CSS module")
}

func TestWebPluginBundleKeepsOutsideFilesOut(t *testing.T) {
	useEsbuild(t)
	outside := t.TempDir()
	private := filepath.Join(outside, "credentials.json")
	require.NoError(t, os.WriteFile(private, []byte("{}"), 0o600))
	const (
		wrongFolder = ", which is outside the plugin's folder"
		throughLink = ", which is reached through a link; copy it into the plugin's folder instead"
		notFound    = "could not build budget: an import was not found"
	)
	for source, want := range map[string]string{
		"// not '" + private + "'\nimport c from '" + private + "'; export default c": `index.jsx line 2 imports "` + private + `"` + wrongFolder,
		"export * from '/no/such/file.json'":                                          `index.jsx line 1 imports "/no/such/file.json"` + wrongFolder,
		"\n\nexport * from '../credentials.json'":                                     `index.jsx line 3 imports "../credentials.json"` + wrongFolder,
		"export * from './lib/outside.js'":                                            `lib/outside.js line 1 imports "../../credentials.json"` + wrongFolder,
		"export * from './linked.json'":                                               `index.jsx line 1 imports "./linked.json"` + throughLink,
		"export * from './linked'":                                                    `index.jsx line 1 imports "./linked"` + throughLink,
		"export * from './shared/credentials.json'":                                   `index.jsx line 1 imports "./shared/credentials.json"` + throughLink,
		"export * from './missing.js'":                                                notFound,
		"export * from 'marked'":                                                      notFound,
		"export * from 'mapped'":                                                      notFound, // by tsconfig.json
		"export default (":                                                            "could not build budget: bun",
	} {
		dir := writePlugin(t, map[string]string{
			"plugin.json": sourceManifest, "index.jsx": source,
			"lib/outside.js": "export * from '../../credentials.json'",
			"tsconfig.json":  `{"compilerOptions":{"paths":{"mapped":["` + private + `"]}}}`,
		})
		require.NoError(t, os.Symlink(private, filepath.Join(dir, "linked.json")))
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, "shared")))
		plugin, _, err := prepare(t, dir)
		require.ErrorContains(t, err, want, source)
		assert.Empty(t, plugin.Bundle)
	}
}

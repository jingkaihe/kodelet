package webplugins

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	sourceManifest  = `{"name":"budget","apiVersion":1,"build":{"index":"index.jsx"}}`
	serviceManifest = `{"name":"budget","apiVersion":1,"build":{"index":"index.jsx","server":"server.js"},"service":{"transport":"stdio","command":"node","args":["server.mjs"]}}`
	registryLock    = `{"packages":{"":{},"node_modules/marked":{"resolved":"https://registry.npmjs.org/marked/-/marked-9.1.6.tgz"}}}`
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

// fakeBuildTools makes these the only programs on PATH. Each logs its folder and
// arguments, and stands in for esbuild if it is asked for an output file.
func fakeBuildTools(t *testing.T, names ...string) (log func() string) {
	t.Helper()
	bin := t.TempDir()
	path := filepath.Join(bin, "log")
	script := `#!/bin/sh
echo "${0##*/} $* | ${PWD##*/}: $(/bin/ls | /usr/bin/tr '\n' ' ')" >> '` + path + `'
for arg; do
  case "$arg" in
    --outfile=*) echo "// built" > "${arg#--outfile=}" ;;
    --metafile=*) echo '{"inputs":{},"outputs":{}}' > "${arg#--metafile=}" ;;
  esac
done
`
	for _, name := range names {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755))
	}
	t.Setenv("PATH", bin)
	return func() string {
		data, err := os.ReadFile(path)
		if !os.IsNotExist(err) {
			require.NoError(t, err)
		}
		return string(data)
	}
}

// useEsbuild runs the esbuild in this checkout in place of npx, without a network.
func useEsbuild(t *testing.T) {
	t.Helper()
	esbuild, err := filepath.Abs("../../sdk/typescript/node_modules/.bin/esbuild")
	require.NoError(t, err)
	if _, err := os.Stat(esbuild); err != nil {
		t.Skip("install the TypeScript SDK's packages to run this test")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nshift 2\nexec '" + esbuild + "' \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "npx"), []byte(script), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "npm"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	path := []string{bin}
	for dir := range strings.SplitSeq(os.Getenv("PATH"), string(os.PathListSeparator)) {
		if _, err := os.Stat(filepath.Join(dir, "bun")); err != nil {
			path = append(path, dir)
		}
	}
	t.Setenv("PATH", strings.Join(path, string(os.PathListSeparator)))
}

func bundle(t *testing.T, dir string) (*Package, error) {
	t.Helper()
	plugin, err := ReadDirectory(dir)
	require.NoError(t, err)
	return plugin, plugin.Prepare(t.Context(), io.Discard)
}

func TestWebPluginBuildManifest(t *testing.T) {
	files := map[string]string{"index.jsx": "// UI", "server.js": "// service", "plugin.json": serviceManifest}
	plugin, err := ReadDirectory(writePlugin(t, files))
	require.NoError(t, err)
	assert.Equal(t, &Build{Index: "index.jsx", Server: "server.js"}, plugin.Build)
	plugin.Approve()
	assert.Error(t, plugin.validate(), "source code must be bundled before it is uploaded")

	outside := filepath.Join(t.TempDir(), "outside.js")
	require.NoError(t, os.WriteFile(outside, []byte("// outside"), 0o644))
	for build, want := range map[string]string{
		`{}`:                                   "build.index",
		`null`:                                 "null",
		`"npm run build"`:                      "plugin.json",
		`{"index":"index.jsx","command":"sh"}`: "command",
		`{"index":"../index.jsx"}`:             "build.index",
		`{"index":"/index.jsx"}`:               "build.index",
		`{"index":"missing.js"}`:               "build.index",
		`{"index":"folder"}`:                   "build.index",
		`{"index":"link.js"}`:                  "build.index",
		`{"index":"index.jsx","server":"index.jsx"}`: "build.server",
	} {
		dir := writePlugin(t, map[string]string{
			"index.jsx": "// UI", "folder/a.js": "", "plugin.json": `{"name":"budget","apiVersion":1,"build":` + build + `}`,
		})
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link.js")))
		_, err := ReadDirectory(dir)
		assert.ErrorContains(t, err, want, build)
	}

	files["plugin.json"] = strings.Replace(serviceManifest, `,"server":"server.js"`, "", 1)
	_, err = ReadDirectory(writePlugin(t, files))
	assert.ErrorContains(t, err, "build.server")
}

func TestWebPluginWithoutBuildIsUploadedAsItIs(t *testing.T) {
	log := fakeBuildTools(t, "bun", "npm", "npx")
	const manifest = `{"name":"budget","apiVersion":1}`
	plugin, err := bundle(t, writePlugin(t, map[string]string{
		"plugin.json": manifest, "index.js": "// built already", "package.json": `{"dependencies":{"marked":"9.1.6"}}`,
	}))
	require.NoError(t, err)
	assert.Equal(t, "// built already", string(plugin.Bundle))
	assert.Empty(t, plugin.Warning())
	assert.Empty(t, log())

	for source, warn := range map[string]bool{
		"import css from './theme.css';":                     true,
		"const a = 1;\nimport \"../setup.js\";":              true,
		"import {\n  one,\n  two,\n} from './a.js'":          true,
		"export { one } from './a.js';":                      true,
		"import { readFile } from 'node:fs';":                false,
		"const help = \"import a from './a.js'\";":           false,
		"export default function activate() { load('./a') }": false,
	} {
		plugin, err := ReadDirectory(writePlugin(t, map[string]string{"plugin.json": manifest, "index.js": source}))
		require.NoError(t, err)
		assert.Equal(t, warn, plugin.Warning() != "", source)
	}
}

func TestWebPluginBuildTools(t *testing.T) {
	dir := writePlugin(t, map[string]string{
		"plugin.json": serviceManifest, "index.jsx": "// UI", "server.js": "// service",
		"package.json": `{"dependencies":{"marked":"9.1.6"}}`, "package-lock.json": registryLock,
		// None of these may reach the tools: they run code, read the environment or
		// replace the lockfile that was checked.
		".npmrc": "", "bunfig.toml": "", "Bun.lock": "", "npm-shrinkwrap.json": "", "node_modules/esbuild/package.json": "",
	})
	require.NoError(t, os.Symlink("/etc/hosts", filepath.Join(dir, "link.js")))
	const copied = "index.jsx package-lock.json package.json plugin.json server.js \n"
	for _, test := range []struct {
		installed []string
		want      []string
	}{
		{[]string{"bun", "npm", "npx"}, []string{
			"bun install --frozen-lockfile --ignore-scripts | source: " + copied,
			"bun x --bun esbuild@" + esbuildVersion,
			"bun x --bun esbuild@" + esbuildVersion,
		}},
		{[]string{"npm", "npx"}, []string{
			"npm ci --ignore-scripts --no-audit --no-fund | source: " + copied,
			"npx --yes esbuild@" + esbuildVersion,
			"npx --yes esbuild@" + esbuildVersion,
		}},
	} {
		log := fakeBuildTools(t, test.installed...)
		plugin, err := bundle(t, dir)
		require.NoError(t, err)
		assert.Equal(t, "// built\n", string(plugin.Bundle))
		assert.Equal(t, "// built\n", string(plugin.Server))
		plugin.Approve()
		assert.NoError(t, plugin.validate())
		lines := strings.SplitAfter(log(), "\n")
		require.Len(t, lines, len(test.want)+1, log())
		for i, want := range test.want {
			assert.True(t, strings.HasPrefix(lines[i], want), lines[i])
		}
		for _, line := range lines[1:3] {
			// npx prefers a package from the folder it runs in, so that must be empty.
			assert.True(t, strings.HasSuffix(line, "| tools: \n"), line)
		}
	}
	for _, installed := range [][]string{nil, {"npm"}, {"npx"}} {
		log := fakeBuildTools(t, installed...)
		_, err := bundle(t, dir)
		assert.ErrorContains(t, err, "building budget needs Bun or Node.js")
		assert.Empty(t, log())
	}
}

func TestWebPluginBuildPackages(t *testing.T) {
	const manifest = `{"dependencies":{"marked":"9.1.6"}}`
	for name, test := range map[string]struct{ packageJSON, lock, want string }{
		"no lockfile":      {manifest, "", "package-lock.json"},
		"dev dependencies": {`{"devDependencies":{"marked":"9.1.6"}}`, "", "package-lock.json"},
		"old lockfile":     {manifest, `{"lockfileVersion":1,"dependencies":{}}`, "package-lock.json"},
		"local folder":     {manifest, `{"packages":{"node_modules/private":{"resolved":"../private","link":true}}}`, "private"},
		"hidden folder":    {manifest, `{"packages":{"node_modules/private":{"resolved":"../private","inBundle":true}}}`, "private"},
		"local file":       {manifest, `{"packages":{"node_modules/private":{"resolved":"file:/private.tgz"}}}`, "private"},
		"git repository":   {manifest, `{"packages":{"node_modules/private":{"resolved":"git+ssh://git@example.test/a/b.git"}}}`, "private"},
		"plain HTTP":       {manifest, `{"packages":{"node_modules/private":{"resolved":"http://example.test/a.tgz"}}}`, "private"},
	} {
		log := fakeBuildTools(t, "bun")
		files := map[string]string{"plugin.json": sourceManifest, "index.jsx": "// UI", "package.json": test.packageJSON}
		if test.lock != "" {
			files["package-lock.json"] = test.lock
		}
		_, err := bundle(t, writePlugin(t, files))
		assert.ErrorContains(t, err, test.want, name)
		assert.Empty(t, log(), name)
	}

	// A package that comes inside another one has no address of its own.
	log := fakeBuildTools(t, "bun")
	bundled := strings.Replace(registryLock, `"":{}`, `"":{},"node_modules/a/node_modules/b":{"inBundle":true}`, 1)
	_, err := bundle(t, writePlugin(t, map[string]string{
		"plugin.json": sourceManifest, "index.jsx": "// UI", "package.json": manifest, "package-lock.json": bundled,
	}))
	require.NoError(t, err)
	assert.Contains(t, log(), "bun install")

	log = fakeBuildTools(t, "bun")
	_, err = bundle(t, writePlugin(t, map[string]string{
		"plugin.json": sourceManifest, "index.jsx": "// UI", "package.json": `{"type":"module"}`,
	}))
	require.NoError(t, err)
	assert.NotContains(t, log(), "install")
}

func TestWebPluginBuildStops(t *testing.T) {
	bin, temp := t.TempDir(), t.TempDir()
	started := filepath.Join(bin, "started")
	script := "#!/bin/sh\n/bin/sleep 60 &\necho $! > '" + started + "'\nwait\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "bun"), []byte(script), 0o755))
	t.Setenv("PATH", bin)
	t.Setenv("TMPDIR", temp)
	plugin, err := ReadDirectory(writePlugin(t, map[string]string{"plugin.json": sourceManifest, "index.jsx": "// UI"}))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- plugin.Prepare(ctx, io.Discard) }()
	var pid int
	require.Eventually(t, func() bool {
		data, _ := os.ReadFile(started)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		return pid > 0
	}, 10*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(20 * time.Second):
		t.Fatal("the build kept running")
	}
	assert.Eventually(t, func() bool { return unix.Kill(pid, 0) != nil }, 10*time.Second, 10*time.Millisecond)
	left, err := os.ReadDir(temp)
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestWebPluginBundle(t *testing.T) {
	useEsbuild(t)
	dir := writePlugin(t, map[string]string{
		"plugin.json":   serviceManifest,
		"index.jsx":     "import css from './look.css';\nimport art from './art.webp';\nimport { label } from './label.ts';\nexport default ({ React }) => <img alt={label} src={art} title={css} />;",
		"look.css":      ".a { color: red; background: url(./missing.png) }",
		"art.webp":      "picture",
		"label.ts":      "export const label: string = 'Budget';",
		"server.js":     "import { basename } from 'node:path';\nconsole.log(basename('/a/service'));",
		"tsconfig.json": `{"compilerOptions":{"jsx":"react-jsx"}}`,
	})
	before, err := os.ReadDir(dir)
	require.NoError(t, err)
	plugin, err := bundle(t, dir)
	require.NoError(t, err)
	js := string(plugin.Bundle)
	for _, want := range []string{"React.createElement", "data:image/webp,picture", "url(./missing.png)", "Budget"} {
		assert.Contains(t, js, want)
	}
	assert.Contains(t, string(plugin.Server), `from "node:path"`)
	after, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Equal(t, before, after, "building must not change the plugin's folder")
}

func TestWebPluginBundleKeepsOutsideFilesOut(t *testing.T) {
	useEsbuild(t)
	outside := t.TempDir()
	private := filepath.Join(outside, "credentials.json")
	require.NoError(t, os.WriteFile(private, []byte(`{"token":"SECRET"}`), 0o600))
	const (
		wrongFolder = "which is outside the plugin's folder"
		throughLink = "which is reached through a link"
	)
	for name, test := range map[string]struct{ source, want string }{
		"full path":        {"// a comment\nimport c from '" + private + "';\nexport default c", `index.jsx line 2 imports "` + private + `", ` + wrongFolder},
		"missing path":     {"import c from '/no/such/file.json';\nexport default c", `index.jsx line 1 imports "/no/such/file.json", ` + wrongFolder},
		"relative path":    {"\n\nimport c from '../credentials.json';\nexport default c", `index.jsx line 3 imports "../credentials.json", ` + wrongFolder},
		"from a subfolder": {"export * from './lib/outside.js'", `lib/outside.js line 1 imports "../../credentials.json", ` + wrongFolder},
		"linked file":      {"import c from './linked.json';\nexport default c", `index.jsx line 1 imports "./linked.json", ` + throughLink},
		"no extension":     {"import c from './linked';\nexport default c", `index.jsx line 1 imports "./linked", ` + throughLink},
		"linked folder":    {"import c from './shared/credentials.json';\nexport default c", `index.jsx line 1 imports "./shared/credentials.json", ` + throughLink},
		"remote code":      {"import x from 'https://example.test/x.js'; export default x", "https://example.test/x.js"},
		"later import":     {"export default () => import('https://example.test/x.js')", "https://example.test/x.js"},
		"missing package":  {"import x from 'marked'; export default x", "could not build budget: npx"},
		"missing file":     {"export * from './lib/missing.js'", "could not build budget: npx"},
		"syntax error":     {"export default (", "could not build budget: npx"},
		"path mapping":     {"import c from 'mapped'; export default c", "could not build budget: npx"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writePlugin(t, map[string]string{
				"plugin.json":    sourceManifest,
				"index.jsx":      test.source,
				"lib/outside.js": "export { default } from '../../credentials.json'",
				"lib/missing.js": "export { default } from '../missing.json'",
				"tsconfig.json":  `{"compilerOptions":{"paths":{"mapped":["` + private + `"]}}}`,
			})
			require.NoError(t, os.Symlink(private, filepath.Join(dir, "linked.json")))
			require.NoError(t, os.Symlink(outside, filepath.Join(dir, "shared")))
			plugin, err := bundle(t, dir)
			require.ErrorContains(t, err, test.want)
			assert.Empty(t, plugin.Bundle)
		})
	}
}

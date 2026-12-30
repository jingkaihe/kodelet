package webplugins

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/pkg/errors"
)

const (
	esbuildPackage = "esbuild@0.28.1"
	buildTimeout   = 5 * time.Minute
	outsideFolder  = "is outside the plugin's folder"
)

// Build names the source files that the installing client bundles. It never
// reaches the server.
type Build struct {
	Index  string `json:"index"`
	Server string `json:"server,omitempty"`
}

// Package is a plugin folder on the installing client. Its request is ready to
// upload once it is prepared and approved.
type Package struct {
	InstallRequest
	Build *Build
	dir   string
}

var (
	// This matches esbuild's error for an import: what it names, and the file and line.
	unresolvedImport = regexp.MustCompile(`Could not resolve ("(?:[^"\\]|\\.)*")\s+source/(.+):(\d+):\d+:\n`)

	fileImport = regexp.MustCompile("(?m)^(?:import|export)\\b[^'\"`();=]*['\"]\\.\\.?/")

	// These configure a package manager, or replace the lockfile that is checked.
	// Names with a leading dot, such as .npmrc, are left out too.
	skippedSource = []string{"node_modules", "bun.lock", "bun.lockb", "bunfig.toml", "npm-shrinkwrap.json"}

	bundleFlags = []string{
		"--bundle", "--format=esm", "--log-level=warning", "--color=false", "--tsconfig-raw={}", "--loader:.css=text",
		"--loader:.avif=dataurl", "--loader:.gif=dataurl", "--loader:.jpeg=dataurl", "--loader:.jpg=dataurl",
		"--loader:.png=dataurl", "--loader:.svg=dataurl", "--loader:.webp=dataurl", "--loader:.woff2=dataurl",
	}
)

func (b *Build) validate(dir string, m Manifest) error {
	if (b.Server != "") != m.hasServerScript() {
		return errors.New("set build.server if the service uses server.mjs, and only then")
	}
	for _, path := range []string{b.Index, cmp.Or(b.Server, b.Index)} {
		info, err := os.Lstat(filepath.Join(dir, path))
		if err != nil || !filepath.IsLocal(path) || !info.Mode().IsRegular() {
			return errors.Errorf("build must name files in the plugin's folder, not %q", path)
		}
	}
	return nil
}

// Warning reports a plugin that installs but is unlikely to load, because its
// author left out the build settings.
func (p *Package) Warning() string {
	if p.Build != nil || !fileImport.Match(p.Bundle) {
		return ""
	}
	return "index.js imports other files, which won't load. If it's source code, add build to plugin.json"
}

// Prepare bundles a plugin's source code, and does nothing to one that is already
// built. It downloads packages, so it needs the user's approval, but doesn't run
// the plugin's code. The plugin's folder stays unchanged.
func (p *Package) Prepare(ctx context.Context, out io.Writer) error {
	if p.Build == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	work, err := os.MkdirTemp("", "kodelet-web-plugin-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	// esbuild reports real paths, and macOS links its temporary folder.
	if work, err = filepath.EvalSymlinks(work); err != nil {
		return err
	}
	if err := p.build(ctx, work, out); err != nil {
		return errors.Wrapf(err, "could not build %s", p.Manifest.Name)
	}
	return p.readBundles(work)
}

// build writes the bundles to work, and the source code that they come from to
// work/source. esbuild runs outside source, since npx prefers a copy that the
// plugin's own packages supply.
func (p *Package) build(ctx context.Context, work string, out io.Writer) error {
	install, esbuild, err := buildTools()
	if err != nil {
		return err
	}
	source := filepath.Join(work, "source")
	links, err := copySource(source, p.dir, p.Manifest.Name)
	if err != nil {
		return err
	}
	lock, err := os.ReadFile(filepath.Join(source, "package-lock.json"))
	if err == nil {
		if err := checkLockfile(lock); err != nil {
			return err
		}
		// npm and Bun print different summaries, which only matter if they fail.
		var log bytes.Buffer
		if err := runTool(ctx, source, &log, install); err != nil {
			_, _ = log.WriteTo(out)
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	index := slices.Concat(esbuild, []string{"source/" + p.Build.Index, "--outfile=index.js", "--jsx=transform"})
	if err := bundle(ctx, work, out, index, links); err != nil {
		return err
	}
	if err := attachStyles(work, p.Build.Index); err != nil || p.Build.Server == "" {
		return err
	}
	return bundle(ctx, work, out, slices.Concat(esbuild,
		[]string{"source/" + p.Build.Server, "--outfile=" + serverScript, "--platform=node", "--target=node22"}), links)
}

// buildTools returns the commands that install packages and run esbuild. Both run
// the same esbuild version, so a plugin doesn't depend on which one built it.
func buildTools() (install, esbuild []string, err error) {
	if _, err := exec.LookPath("bun"); err == nil {
		return []string{"bun", "install", "--frozen-lockfile", "--ignore-scripts"},
			[]string{"bun", "x", "--silent", "--bun", esbuildPackage}, nil
	}
	if _, err := exec.LookPath("npx"); err == nil {
		return []string{"npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"},
			[]string{"npx", "--yes", esbuildPackage}, nil
	}
	return nil, nil, errors.New("it needs Bun or Node.js; install either one and try again")
}

// attachStyles adds the stylesheet of the plugin's CSS modules to index.js, which
// is the only file that the page loads.
func attachStyles(work, source string) error {
	css, err := os.ReadFile(filepath.Join(work, "index.css"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(work, "files.json"))
	if err != nil {
		return err
	}
	var built struct {
		Outputs map[string]struct {
			Exports []string `json:"exports"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(data, &built); err != nil {
		return errors.Wrap(err, "invalid list of bundled files")
	}
	if slices.Contains(built.Outputs["index.js"].Exports, "css") {
		return errors.Errorf("%s exports css and also imports a CSS module; move that CSS into a module", source)
	}
	literal, err := json.Marshal(string(css))
	if err != nil {
		return errors.Wrap(err, "invalid CSS")
	}
	index, err := os.OpenFile(filepath.Join(work, "index.js"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(index, "var kodelet_styles = %s;\nexport { kodelet_styles as css };\n", literal)
	return cmp.Or(err, index.Close())
}

// copySource copies regular files, so that a link can't bring in other files. It
// returns the links that it left out.
func copySource(dest, dir, plugin string) (links []string, err error) {
	// Names such as draft-meter and draft can't be told apart once files follow them.
	scope := plugin + "-" + digest([]byte(plugin))[:6] + "-"
	files := os.DirFS(dir)
	err = fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Compare in lower case, since a file system may ignore case.
		name := strings.ToLower(entry.Name())
		skip := path != "." && name[0] == '.' || slices.Contains(skippedSource, name)
		switch target := filepath.Join(dest, path); {
		case entry.IsDir() && skip:
			return fs.SkipDir
		case entry.IsDir():
			return os.Mkdir(target, 0o700)
		case entry.Type().IsRegular() && !skip:
			data, err := fs.ReadFile(files, path)
			if err != nil {
				return err
			}
			// esbuild names the classes of a CSS module after its real file. Imports still
			// find it through a link, and no other plugin can have the same class.
			if strings.HasSuffix(entry.Name(), ".module.css") {
				if err := os.Symlink(scope+entry.Name(), target); err != nil {
					return err
				}
				target = filepath.Join(filepath.Dir(target), scope+entry.Name())
			}
			return os.WriteFile(target, data, 0o600)
		case entry.Type() == fs.ModeSymlink:
			links = append(links, path)
		}
		return nil
	})
	return links, err
}

// checkLockfile accepts only packages that are downloaded over HTTPS. A package
// manager would copy a local one into the plugin.
func checkLockfile(data []byte) error {
	var lock struct {
		Packages map[string]struct {
			Resolved string `json:"resolved"`
			Link     bool   `json:"link"`
			InBundle bool   `json:"inBundle"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return errors.Wrap(err, "invalid package-lock.json")
	}
	if len(lock.Packages) == 0 {
		return errors.New("package-lock.json lists no packages; update it with npm 7 or newer")
	}
	for name, p := range lock.Packages {
		insideAnother := p.InBundle && p.Resolved == ""
		if name != "" && (p.Link || !insideAnother && !strings.HasPrefix(p.Resolved, "https://")) {
			return errors.Errorf("package-lock.json must get %q from an https:// address", name)
		}
	}
	return nil
}

func runTool(ctx context.Context, dir string, out io.Writer, command []string) error {
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "NODE_PATH=", "npm_config_update_notifier=false", "npm_config_progress=false")
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second
	osutil.SetProcessGroup(cmd)
	osutil.SetProcessGroupKill(cmd)
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Wrap(err, command[0])
}

// bundle runs esbuild in work, and refuses a bundle with files from elsewhere on
// this machine.
func bundle(ctx context.Context, work string, out io.Writer, esbuild, links []string) error {
	var log bytes.Buffer
	command := slices.Concat(esbuild, bundleFlags, []string{"--metafile=files.json"})
	if err := runTool(ctx, work, io.MultiWriter(out, &log), command); err != nil {
		return cmp.Or(explainUnresolved(log.String(), links), err)
	}
	data, err := os.ReadFile(filepath.Join(work, "files.json"))
	if err != nil {
		return err
	}
	var bundled struct {
		Inputs map[string]struct {
			Imports []struct {
				Path     string `json:"path"`
				Original string `json:"original"`
			} `json:"imports"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal(data, &bundled); err != nil {
		return errors.Wrap(err, "invalid list of bundled files")
	}
	var outside string
	for _, input := range slices.Sorted(maps.Keys(bundled.Inputs)) {
		if isOutside(input) {
			outside = filepath.Join(work, input)
			continue
		}
		for _, imported := range bundled.Inputs[input].Imports {
			if _, ok := bundled.Inputs[imported.Path]; ok && isOutside(imported.Path) {
				return importError(findImport(work, input, imported.Original), imported.Original, outsideFolder)
			}
		}
	}
	if outside != "" {
		return errors.Errorf("it imports %s, which %s", outside, outsideFolder)
	}
	return nil
}

// isOutside reports whether a bundled file is from elsewhere on this machine. esbuild
// marks what isn't a file, such as <data:...> and (disabled):source/a.js.
func isOutside(input string) bool {
	return !strings.HasPrefix(input, "source/") && !strings.HasPrefix(input, "<") && !strings.HasPrefix(input, "(disabled):")
}

func importError(where, specifier, reason string) error {
	return errors.Errorf("%s imports %q, which %s", where, specifier, reason)
}

// findImport names a file and the line that imports a path. esbuild lists the files
// in a bundle without those lines, so this looks for the path in quotes.
func findImport(work, input, specifier string) string {
	name := strings.TrimPrefix(input, "source/")
	source, _ := os.ReadFile(filepath.Join(work, input))
	quoted := regexp.MustCompile("['\"`]" + regexp.QuoteMeta(specifier) + "['\"`]")
	for i, line := range strings.Split(string(source), "\n") {
		if quoted.MatchString(line) && !strings.HasPrefix(strings.TrimSpace(line), "//") {
			return fmt.Sprintf("%s line %d", name, i+1)
		}
	}
	return name
}

// explainUnresolved says why esbuild couldn't find an import, or returns nil if it
// failed for another reason.
func explainUnresolved(log string, links []string) error {
	for _, match := range unresolvedImport.FindAllStringSubmatch(log, -1) {
		specifier, _ := strconv.Unquote(match[1])
		target := specifier
		if strings.HasPrefix(specifier, ".") {
			target = filepath.Join(filepath.Dir(match[2]), specifier)
		} else if !filepath.IsAbs(specifier) {
			continue
		}
		where := match[2] + " line " + match[3]
		if !filepath.IsLocal(target) {
			return importError(where, specifier, outsideFolder)
		}
		if slices.ContainsFunc(links, func(link string) bool {
			return target == link || strings.HasPrefix(target, link+"/") ||
				target == strings.TrimSuffix(link, filepath.Ext(link))
		}) {
			return importError(where, specifier, "is reached through a link; copy it into the plugin's folder instead")
		}
	}
	if strings.Contains(log, "Could not resolve") {
		return errors.New("an import was not found; a plugin can use files in its own folder and packages in its package-lock.json")
	}
	return nil
}

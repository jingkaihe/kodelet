package webplugins

import (
	"bytes"
	"context"
	"encoding/json/v2"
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
	esbuildVersion = "0.28.1"
	buildTimeout   = 5 * time.Minute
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
	unresolvedImport = regexp.MustCompile(`Could not resolve ("(?:[^"\\]|\\.)*")\s+(.+):(\d+):\d+:\n`)

	fileImport = regexp.MustCompile("(?m)^(?:import|export)\\b[^'\"`();=]*['\"]\\.\\.?/")

	// These run code, or replace the lockfile that is checked, when a package
	// manager finds them. Names with a leading dot, such as .npmrc, are left out too.
	unsafeSource = []string{"node_modules", "bun.lock", "bun.lockb", "bunfig.toml", "npm-shrinkwrap.json"}

	bundleFlags = []string{
		"--bundle", "--format=esm", "--log-level=warning", "--color=false", "--tsconfig-raw={}", "--loader:.css=text",
		"--loader:.avif=dataurl", "--loader:.gif=dataurl", "--loader:.jpeg=dataurl", "--loader:.jpg=dataurl",
		"--loader:.png=dataurl", "--loader:.svg=dataurl", "--loader:.webp=dataurl", "--loader:.woff2=dataurl",
	}
)

func (b *Build) validate(dir *os.File, m Manifest) error {
	if err := checkSource(dir, b.Index); err != nil {
		return errors.Wrap(err, "invalid build.index")
	}
	if b.Server == "" {
		if m.hasServerScript() {
			return errors.New("build.server must name the source of the service's server.mjs")
		}
		return nil
	}
	if !m.hasServerScript() {
		return errors.New("build.server requires a stdio service with a server.mjs argument")
	}
	return errors.Wrap(checkSource(dir, b.Server), "invalid build.server")
}

func checkSource(dir *os.File, path string) error {
	if !filepath.IsLocal(path) {
		return errors.New("expected the path of a file in the plugin's folder")
	}
	info, err := os.Lstat(filepath.Join(dir.Name(), path))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.Errorf("%s is not a regular file", path)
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
	name := p.Manifest.Name
	tools, err := findBuildTools()
	if err != nil {
		return errors.Wrapf(err, "building %s needs Bun or Node.js", name)
	}
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	if err := p.build(ctx, tools, out); err != nil {
		return errors.Wrapf(err, "could not build %s", name)
	}
	return p.Manifest.validateFiles(p.Bundle, p.Server)
}

func (p *Package) build(ctx context.Context, tools buildTools, out io.Writer) error {
	work, err := os.MkdirTemp("", "kodelet-web-plugin-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	// esbuild reports real paths, and macOS links its temporary folder.
	if work, err = filepath.EvalSymlinks(work); err != nil {
		return err
	}
	b := bundler{
		tools: tools, out: out,
		source: filepath.Join(work, "source"), dist: filepath.Join(work, "dist"), cwd: filepath.Join(work, "tools"),
	}
	for _, dir := range []string{b.source, b.dist, b.cwd} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	}
	if b.links, err = copySource(b.source, p.dir); err != nil {
		return errors.Wrap(err, "cannot copy the source code")
	}
	if err := b.installPackages(ctx); err != nil {
		return err
	}
	bundle, err := b.bundle(ctx, p.Build.Index, "index.js", MaxBundleBytes, "--jsx=transform")
	if err != nil {
		return err
	}
	var server []byte
	if p.Build.Server != "" {
		server, err = b.bundle(ctx, p.Build.Server, serverScript, MaxServerBytes, "--platform=node", "--target=node22")
		if err != nil {
			return err
		}
	}
	p.Bundle, p.Server = bundle, server
	return nil
}

// buildTools holds the start of each command. Both run the same esbuild version, so
// that a plugin doesn't depend on which one built it.
type buildTools struct {
	install, esbuild []string
}

func findBuildTools() (buildTools, error) {
	const esbuild = "esbuild@" + esbuildVersion
	if bun, err := exec.LookPath("bun"); err == nil {
		return buildTools{
			install: []string{bun, "install", "--frozen-lockfile", "--ignore-scripts"},
			esbuild: []string{bun, "x", "--bun", esbuild},
		}, nil
	}
	npm, npmErr := exec.LookPath("npm")
	npx, npxErr := exec.LookPath("npx")
	if npmErr != nil || npxErr != nil {
		return buildTools{}, errors.New("install either one and try again")
	}
	return buildTools{
		install: []string{npm, "ci", "--ignore-scripts", "--no-audit", "--no-fund"},
		esbuild: []string{npx, "--yes", esbuild},
	}, nil
}

// copySource copies regular files, so that a link can't bring in other files. It
// returns the links that it left out.
func copySource(dest, dir string) (links []string, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := root.FS()
	err = fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		// Compare in lower case, since a file system may ignore case.
		name := strings.ToLower(entry.Name())
		skip := name[0] == '.' || slices.Contains(unsafeSource, name)
		switch target := filepath.Join(dest, path); {
		case skip && entry.IsDir():
			return fs.SkipDir
		case skip:
			return nil
		case entry.IsDir():
			return os.Mkdir(target, 0o700)
		case entry.Type().IsRegular():
			data, err := fs.ReadFile(files, path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o600)
		case entry.Type()&fs.ModeSymlink != 0:
			links = append(links, path)
		}
		return nil
	})
	return links, err
}

type bundler struct {
	tools             buildTools
	source, dist, cwd string
	links             []string
	out               io.Writer
}

func (b bundler) run(ctx context.Context, dir string, command []string) error {
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "NODE_PATH=", "npm_config_update_notifier=false", "npm_config_progress=false")
	cmd.Stdout, cmd.Stderr = b.out, b.out
	cmd.WaitDelay = time.Second
	osutil.SetProcessGroup(cmd)
	osutil.SetProcessGroupKill(cmd)
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Wrap(err, filepath.Base(command[0]))
}

func (b bundler) installPackages(ctx context.Context) error {
	data, err := os.ReadFile(filepath.Join(b.source, "package.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var manifest struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return errors.Wrap(err, "invalid package.json")
	}
	if len(manifest.Dependencies)+len(manifest.DevDependencies) == 0 {
		return nil
	}
	if err := checkLockfile(filepath.Join(b.source, "package-lock.json")); err != nil {
		return err
	}
	return b.run(ctx, b.source, b.tools.install)
}

// checkLockfile accepts only packages that are downloaded over HTTPS. A package
// manager would copy a local one into the plugin.
func checkLockfile(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("package.json lists packages but there is no package-lock.json; run npm install and include it")
	}
	if err != nil {
		return err
	}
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
		if name == "" || !p.Link && (insideAnother || strings.HasPrefix(p.Resolved, "https://")) {
			continue
		}
		return errors.Errorf("package-lock.json must get %q from an https:// address", name)
	}
	return nil
}

// bundle runs esbuild in an empty folder, since npx prefers a copy that the
// plugin's own packages supply.
func (b bundler) bundle(ctx context.Context, entry, output string, limit int64, flags ...string) ([]byte, error) {
	list := filepath.Join(b.dist, output+".json")
	command := slices.Concat(b.tools.esbuild, []string{filepath.Join(b.source, entry)}, bundleFlags, flags,
		[]string{"--outfile=" + filepath.Join(b.dist, output), "--metafile=" + list})
	var log bytes.Buffer
	b.out = io.MultiWriter(b.out, &log)
	if err := b.run(ctx, b.cwd, command); err != nil {
		if reason := b.explain(log.String()); reason != nil && ctx.Err() == nil {
			return nil, reason
		}
		return nil, err
	}
	data, err := os.ReadFile(list)
	if err != nil {
		return nil, err
	}
	if err := b.checkContents(data, output); err != nil {
		return nil, err
	}
	dir, err := openDirectory(b.dist)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	data, err = readFile(dir, output, limit)
	return data, errors.Wrapf(err, "cannot read the built %s", output)
}

// local converts a path that esbuild reports, relative to the folder it runs in, to
// one in the plugin's folder. It is false for a file from elsewhere.
func (b bundler) local(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(b.cwd, path)
	}
	rel, err := filepath.Rel(b.source, path)
	return rel, err == nil && filepath.IsLocal(rel)
}

func outsideImport(file string, line int, specifier string) error {
	return errors.Errorf("%s line %d imports %q, which is outside the plugin's folder", file, line, specifier)
}

// explain says why esbuild couldn't find a file that the build left out on purpose.
// It returns nil for any other failure, which esbuild's own output explains.
func (b bundler) explain(output string) error {
	for _, match := range unresolvedImport.FindAllStringSubmatch(output, -1) {
		specifier, err := strconv.Unquote(match[1])
		file, ok := b.local(match[2])
		line, _ := strconv.Atoi(match[3])
		if err != nil || !ok {
			continue
		}
		if filepath.IsAbs(specifier) {
			return outsideImport(file, line, specifier)
		}
		if !strings.HasPrefix(specifier, ".") {
			continue
		}
		target := filepath.Join(filepath.Dir(file), specifier)
		if !filepath.IsLocal(target) {
			return outsideImport(file, line, specifier)
		}
		if slices.ContainsFunc(b.links, func(link string) bool {
			return target == link || strings.HasPrefix(target, link+"/") ||
				target == strings.TrimSuffix(link, filepath.Ext(link))
		}) {
			return errors.Errorf("%s line %d imports %q, which is reached through a link; copy it into the plugin's folder instead", file, line, specifier)
		}
	}
	return nil
}

// lineOf finds the line that imports a path, or 0. esbuild lists the files in a
// bundle without saying where they were imported.
func lineOf(source []byte, specifier string) int {
	for _, quote := range []string{"'", "\"", "`"} {
		if before, _, found := bytes.Cut(source, []byte(quote+specifier+quote)); found {
			return bytes.Count(before, []byte("\n")) + 1
		}
	}
	return 0
}

type bundledFile struct {
	Imports []struct {
		Path     string `json:"path"`
		Original string `json:"original"`
	} `json:"imports"`
}

// refuseOutside names the plugin's own import that brought in a file from elsewhere.
func (b bundler) refuseOutside(outside string, inputs map[string]bundledFile, output string) error {
	for _, input := range slices.Sorted(maps.Keys(inputs)) {
		file, ok := b.local(input)
		if !ok {
			continue
		}
		for _, imported := range inputs[input].Imports {
			if _, ok := b.local(imported.Path); ok || !filepath.IsAbs(imported.Original) {
				continue
			}
			source, _ := os.ReadFile(filepath.Join(b.source, file))
			if line := lineOf(source, imported.Original); line > 0 {
				return outsideImport(file, line, imported.Original)
			}
		}
	}
	if !filepath.IsAbs(outside) {
		outside = filepath.Join(b.cwd, outside)
	}
	return errors.Errorf("%s would include %s, which is outside the plugin's folder", output, outside)
}

// checkContents refuses a bundle that contains files from elsewhere on this
// machine, or browser code that would load more from another site.
func (b bundler) checkContents(data []byte, output string) error {
	var list struct {
		Inputs  map[string]bundledFile `json:"inputs"`
		Outputs map[string]struct {
			Imports []struct {
				Path     string `json:"path"`
				External bool   `json:"external"`
			} `json:"imports"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return errors.Wrap(err, "invalid list of bundled files")
	}
	for input := range list.Inputs {
		// esbuild marks what isn't a file, such as a data URL or a module that
		// package.json turns off. Files start with ../ because it runs beside them.
		if strings.HasPrefix(input, "<") || strings.HasPrefix(input, "(disabled):") {
			continue
		}
		if _, ok := b.local(input); !ok {
			return b.refuseOutside(input, list.Inputs, output)
		}
	}
	if output == serverScript {
		return nil
	}
	for _, built := range list.Outputs {
		for _, imported := range built.Imports {
			if imported.External {
				return errors.Errorf("%s would load %s in the browser; include it in the plugin instead", output, imported.Path)
			}
		}
	}
	return nil
}

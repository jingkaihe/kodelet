package webplugins

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/pkg/errors"
)

const (
	esbuildPackage = "esbuild@0.28.1"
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
	fileImport = regexp.MustCompile("(?m)^(?:import|export)\\b[^'\"`();=]*['\"]\\.\\.?/")

	// These configure a package manager, or replace the lockfile that is checked.
	// Names with a leading dot, such as .npmrc, are left out too.
	skippedSource = []string{"node_modules", "bun.lock", "bun.lockb", "bunfig.toml", "npm-shrinkwrap.json"}

	bundleFlags = []string{
		"--bundle", "--format=esm", "--log-level=warning", "--tsconfig-raw={}", "--loader:.css=text",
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
	if err := copySource(source, p.dir); err != nil {
		return err
	}
	lock, err := os.ReadFile(filepath.Join(source, "package-lock.json"))
	if err == nil {
		if err := checkLockfile(lock); err != nil {
			return err
		}
		if err := runTool(ctx, source, out, install); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	index := slices.Concat(esbuild, []string{"source/" + p.Build.Index, "--outfile=index.js", "--jsx=transform"})
	if err := bundle(ctx, work, out, index); err != nil || p.Build.Server == "" {
		return err
	}
	return bundle(ctx, work, out, slices.Concat(esbuild,
		[]string{"source/" + p.Build.Server, "--outfile=" + serverScript, "--platform=node", "--target=node22"}))
}

// buildTools returns the commands that install packages and run esbuild. Both run
// the same esbuild version, so a plugin doesn't depend on which one built it.
func buildTools() (install, esbuild []string, err error) {
	if _, err := exec.LookPath("bun"); err == nil {
		return []string{"bun", "install", "--frozen-lockfile", "--ignore-scripts"},
			[]string{"bun", "x", "--bun", esbuildPackage}, nil
	}
	if _, err := exec.LookPath("npx"); err == nil {
		return []string{"npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"},
			[]string{"npx", "--yes", esbuildPackage}, nil
	}
	return nil, nil, errors.New("it needs Bun or Node.js; install either one and try again")
}

// copySource copies regular files, so that a link can't bring in other files.
func copySource(dest, dir string) error {
	files := os.DirFS(dir)
	return fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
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
			return os.WriteFile(target, data, 0o600)
		}
		return nil
	})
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
func bundle(ctx context.Context, work string, out io.Writer, esbuild []string) error {
	var log bytes.Buffer
	command := slices.Concat(esbuild, bundleFlags, []string{"--metafile=files.json"})
	if err := runTool(ctx, work, io.MultiWriter(out, &log), command); err != nil {
		if strings.Contains(log.String(), "Could not resolve") {
			return errors.New("an import was not found; a plugin can use files in its own folder, except links, and packages in its package-lock.json")
		}
		return err
	}
	data, err := os.ReadFile(filepath.Join(work, "files.json"))
	if err != nil {
		return err
	}
	var bundled struct {
		Inputs map[string]any `json:"inputs"`
	}
	if err := json.Unmarshal(data, &bundled); err != nil {
		return errors.Wrap(err, "invalid list of bundled files")
	}
	for input := range bundled.Inputs {
		// esbuild marks what isn't a file, such as <data:...> and (disabled):source/a.js.
		if !strings.HasPrefix(input, "source/") && !strings.HasPrefix(input, "<") && !strings.HasPrefix(input, "(disabled):") {
			return errors.Errorf("it imports %s, which is outside the plugin's folder", filepath.Join(work, input))
		}
	}
	return nil
}

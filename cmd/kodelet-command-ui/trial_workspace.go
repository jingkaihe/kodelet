package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pkg/errors"
)

// Never use a developer's actual checkout as the trial runner workspace. In
// particular, test data cannot opt itself into loading code or runner settings.
func prepareTrialWorkspace(workspace, fixture string) error {
	if fixture == "" {
		if err := os.Mkdir(filepath.Join(workspace, "src"), 0o700); err != nil {
			return err
		}
		for name, content := range map[string]string{
			"README.md":   "# Sample project\n\nThis file lives on the temporary runner.\n",
			"src/main.ts": "export const greeting = 'Hello from the runner';\n",
			".gitignore":  "dist/\n",
		} {
			if err := os.WriteFile(filepath.Join(workspace, name), []byte(content), 0o600); err != nil {
				return err
			}
		}
		return nil
	}
	var entries, size int64
	if err := filepath.WalkDir(fixture, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == fixture && !entry.IsDir() {
			return errors.New("--fixture must be a directory")
		}
		switch strings.ToLower(entry.Name()) {
		case ".git", ".kodelet", "kodelet-config.yaml":
			return errors.Errorf("use plain test data, not a checkout or configuration: %s", path)
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return errors.Errorf("fixture contains a link or special file: %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		entries++
		size += info.Size()
		if entries > 10000 || size > 32<<20 {
			return errors.New("use a smaller fixture (at most 10,000 entries and 32 MiB)")
		}
		return nil
	}); err != nil {
		return err
	}
	return os.CopyFS(workspace, os.DirFS(fixture))
}

// id came from the validated manifest. Install just the directory the user
// explicitly selected, not its repository, sibling extensions or PATH tools.
func copyTrialExtension(home, id, dir string) error {
	plugin, name, ok := strings.Cut(id, "/")
	if !ok || !filepath.IsLocal(plugin) || filepath.Base(name) != name || !filepath.IsLocal(name) {
		return errors.New("invalid runnerRpc extension")
	}
	if err := validateTrialExtension(dir); err != nil {
		return err
	}
	dest := filepath.Join(home, ".kodelet", "plugins", plugin, "extensions", name)
	return os.CopyFS(dest, os.DirFS(dir))
}

func validateTrialExtension(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	count := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "kodelet-extension-") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || entry.Name() == "kodelet-extension-" {
			return errors.Errorf("%s must be a regular executable in --extension", entry.Name())
		}
		count++
	}
	if count != 1 {
		return errors.New("--extension should contain one executable named kodelet-extension-<name>")
	}
	return nil
}

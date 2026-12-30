package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pkg/errors"
)

// builtinMarker is in the folders that Kodelet wrote, and says what it wrote. A
// skill without one belongs to the user.
const builtinMarker = ".installed-by-kodelet"

// InstallBuiltin writes a skill that ships with Kodelet to the user's skills, or
// replaces the one that another version wrote. It never touches a skill of the
// same name that someone else put there.
func InstallBuiltin(source fs.FS, name string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.Wrap(err, "failed to get user home directory")
	}
	root := filepath.Join(home, ".kodelet", "skills")
	target := filepath.Join(root, name)
	digest, err := digestOf(source)
	if err != nil {
		return errors.Wrapf(err, "failed to read the built-in skill %s", name)
	}
	info, err := os.Lstat(target)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Wrap(err, "failed to inspect the installed skill")
	}
	if exists {
		if !info.IsDir() {
			return nil // A link leads to someone's own copy.
		}
		installed, err := os.ReadFile(filepath.Join(target, builtinMarker))
		if errors.Is(err, fs.ErrNotExist) || err == nil && string(installed) == digest {
			return nil
		}
		if err != nil {
			return errors.Wrap(err, "failed to inspect the installed skill")
		}
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return errors.Wrap(err, "failed to create the skills folder")
	}
	// Discovery looks one level down, so it can't find a half-written skill here.
	stage, err := os.MkdirTemp(root, ".installing-*")
	if err != nil {
		return errors.Wrap(err, "failed to prepare the skill")
	}
	defer os.RemoveAll(stage)
	next := filepath.Join(stage, "next")
	if err := writeSkill(source, next, digest); err != nil {
		return errors.Wrapf(err, "failed to write the skill %s", name)
	}
	if exists {
		if err := os.Rename(target, filepath.Join(stage, "previous")); err != nil {
			return errors.Wrap(err, "failed to replace the installed skill")
		}
	}
	return errors.Wrap(os.Rename(next, target), "failed to install the skill")
}

func digestOf(source fs.FS) (string, error) {
	hash := sha256.New()
	err := eachFile(source, func(path string, data []byte) error {
		fmt.Fprintf(hash, "%s\x00%d\x00", path, len(data))
		_, err := hash.Write(data)
		return err
	})
	return hex.EncodeToString(hash.Sum(nil)), err
}

func writeSkill(source fs.FS, dir, digest string) error {
	err := eachFile(source, func(path string, data []byte) error {
		target := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if bytes.HasPrefix(data, []byte("#!")) {
			mode = 0o755 // Embedded files don't keep this.
		}
		return os.WriteFile(target, data, mode)
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, builtinMarker), []byte(digest), 0o644)
}

func eachFile(source fs.FS, visit func(path string, data []byte) error) error {
	return fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(source, path)
		if err != nil {
			return err
		}
		return visit(path, data)
	})
}

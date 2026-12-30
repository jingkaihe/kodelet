package skills

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pkg/errors"
)

// builtinMarker is in the folders that Kodelet wrote. A skill without one
// belongs to the user.
const builtinMarker = ".installed-by-kodelet"

// InstallBuiltin writes a skill that ships with Kodelet to the user's skills, in
// place of the copy that an earlier start wrote. It never touches a skill of the
// same name that someone else put there.
func InstallBuiltin(source fs.FS, name string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.Wrap(err, "failed to get user home directory")
	}
	root := filepath.Join(home, ".kodelet", "skills")
	target := filepath.Join(root, name)
	info, err := os.Lstat(target)
	exists := err == nil
	if exists {
		// A link leads to someone's own copy.
		if _, err := os.Stat(filepath.Join(target, builtinMarker)); err != nil || !info.IsDir() {
			return nil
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
	if err := os.CopyFS(next, source); err != nil {
		return errors.Wrapf(err, "failed to write the skill %s", name)
	}
	if err := os.WriteFile(filepath.Join(next, builtinMarker), nil, 0o644); err != nil {
		return errors.Wrapf(err, "failed to write the skill %s", name)
	}
	if exists {
		if err := os.Rename(target, filepath.Join(stage, "previous")); err != nil {
			return errors.Wrap(err, "failed to replace the installed skill")
		}
	}
	return errors.Wrap(os.Rename(next, target), "failed to install the skill")
}

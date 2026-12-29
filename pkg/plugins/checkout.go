package plugins

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/pkg/errors"
)

// Checkout is a temporary clone of a plugin repository.
type Checkout struct {
	Repo string
	Dir  string
}

// CloneRepo clones a GitHub repository, at a branch or tag if ref is set. The
// caller closes the checkout.
func CloneRepo(ctx context.Context, repo, ref string) (*Checkout, error) {
	if err := ValidateRepoName(repo); err != nil {
		return nil, err
	}
	if err := osutil.ValidateGHCLI(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "kodelet-plugin-*")
	if err != nil {
		return nil, errors.Wrap(err, "failed to create temp directory")
	}
	checkout := &Checkout{Repo: repo, Dir: dir}

	args := []string{"repo", "clone", repo, dir, "--"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, "--depth", "1")
	cmd := exec.CommandContext(ctx, "gh", args...)
	if output, err := cmd.CombinedOutput(); err != nil {
		checkout.Close()
		return nil, errors.Wrapf(err, "failed to clone repository: %s", string(output))
	}
	return checkout, nil
}

// Close deletes the clone.
func (c *Checkout) Close() {
	_ = os.RemoveAll(c.Dir)
}

// Commit returns the full ID of the commit that was cloned.
func (c *Checkout) Commit(ctx context.Context) (string, error) {
	output, err := exec.CommandContext(ctx, "git", "-C", c.Dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", errors.Wrap(err, "failed to read the cloned commit")
	}
	return strings.TrimSpace(string(output)), nil
}

// WebPluginDirs lists the prebuilt web plugins in the repository, which are the
// folders in web-plugins/ with a plugin.json. It doesn't follow links, so a
// repository can't offer other files on this machine.
func (c *Checkout) WebPluginDirs() ([]string, error) {
	root := filepath.Join(c.Dir, webPluginsSubdir)
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to read web plugins")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read web plugins")
	}
	var dirs []string
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, "plugin.json")); err == nil {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}

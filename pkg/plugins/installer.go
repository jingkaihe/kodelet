package plugins

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pkg/errors"
)

// ValidateRepoName validates a GitHub repository name format.
// Expected format: "owner/repo" (e.g., "jingkaihe/skills").
// Returns an error if the format is invalid.
func ValidateRepoName(repo string) error {
	if repo == "" {
		return errors.New("repository name cannot be empty")
	}
	if !strings.Contains(repo, "/") {
		return errors.Errorf("invalid repository format %q: expected 'owner/repo'", repo)
	}
	parts := strings.SplitN(repo, "/", 2)
	if parts[0] == "" || parts[1] == "" {
		return errors.Errorf("invalid repository format %q: owner and repo cannot be empty", repo)
	}
	return nil
}

// repoToPluginName converts a GitHub repo path to a plugin name.
// Expected format: "owner/repo" (e.g., "jingkaihe/skills" -> "jingkaihe@skills").
// If the input doesn't contain a slash, it returns the input unchanged.
// Only the first slash is replaced to handle nested paths correctly.
func repoToPluginName(repo string) string {
	if !strings.Contains(repo, "/") {
		return repo
	}
	return strings.Replace(repo, "/", "@", 1)
}

// pluginNameToPrefix converts a plugin name to a prefix for skills/recipes
// e.g., "jingkaihe@skills" -> "jingkaihe/skills/"
func pluginNameToPrefix(name string) string {
	return strings.Replace(name, "@", "/", 1) + "/"
}

// Installer handles plugin installation from GitHub repositories
type Installer struct {
	global    bool
	force     bool
	targetDir string
	homeDir   string
}

// InstallerOption configures an Installer instance
type InstallerOption func(*Installer)

// WithGlobal installs plugins to the global directory
func WithGlobal(global bool) InstallerOption {
	return func(i *Installer) {
		i.global = global
	}
}

// WithForce overwrites existing plugins
func WithForce(force bool) InstallerOption {
	return func(i *Installer) {
		i.force = force
	}
}

// NewInstaller creates a new plugin installer
func NewInstaller(opts ...InstallerOption) (*Installer, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get home directory")
	}

	i := &Installer{
		homeDir: homeDir,
	}

	for _, opt := range opts {
		opt(i)
	}

	if i.global {
		i.targetDir = filepath.Join(homeDir, kodeletDir)
	} else {
		i.targetDir = kodeletDir
	}

	return i, nil
}

// InstallResult contains information about installed plugins
type InstallResult struct {
	PluginName string
	Skills     []string
	Recipes    []string
	Extensions []string
	Commands   []string
}

// ErrNoPlugins means that a repository has nothing to install on this machine.
var ErrNoPlugins = errors.New("no plugins found in repository (expected skills/, recipes/, extensions/, web-plugins/ or commands/ with --global)")

// Install copies machine-local plugins. Web plugins belong to a server instead.
func (i *Installer) Install(checkout *Checkout) (*InstallResult, error) {
	tempDir := checkout.Dir

	// Use org@repo format to avoid collisions and nested directories
	// e.g., "jingkaihe/skills" becomes "jingkaihe@skills"
	pluginName := repoToPluginName(checkout.Repo)

	pluginDir := filepath.Join(i.targetDir, pluginsSubdir, pluginName)
	if err := i.CheckExisting(checkout.Repo); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(pluginDir); err != nil {
		return nil, errors.Wrap(err, "failed to remove existing plugin")
	}

	result := &InstallResult{
		PluginName: pluginName,
	}

	skillsDir := filepath.Join(tempDir, skillsSubdir)
	if skills, err := i.findSkills(skillsDir); err == nil && len(skills) > 0 {
		destSkillsDir := filepath.Join(pluginDir, skillsSubdir)
		if err := os.MkdirAll(destSkillsDir, 0o755); err != nil {
			return nil, errors.Wrap(err, "failed to create skills directory")
		}
		for _, skill := range skills {
			skillName := filepath.Base(skill)
			if err := i.copyDir(skill, filepath.Join(destSkillsDir, skillName)); err != nil {
				return nil, errors.Wrapf(err, "failed to install skill %s", skillName)
			}
			result.Skills = append(result.Skills, skillName)
		}
	}

	recipesDir := filepath.Join(tempDir, recipesSubdir)
	if recipes, err := i.findRecipes(recipesDir); err == nil && len(recipes) > 0 {
		destRecipesDir := filepath.Join(pluginDir, recipesSubdir)
		if err := os.MkdirAll(destRecipesDir, 0o755); err != nil {
			return nil, errors.Wrap(err, "failed to create recipes directory")
		}
		for _, recipe := range recipes {
			if err := i.installRecipe(recipe, recipesDir, destRecipesDir); err != nil {
				relPath, _ := filepath.Rel(recipesDir, recipe)
				return nil, errors.Wrapf(err, "failed to install recipe %s", relPath)
			}
			relPath, _ := filepath.Rel(recipesDir, recipe)
			recipeName := strings.TrimSuffix(relPath, ".md")
			result.Recipes = append(result.Recipes, recipeName)
		}
	}

	extensionsDir := filepath.Join(tempDir, extensionsSubdir)
	if extensions, err := i.findExtensions(extensionsDir); err == nil && len(extensions) > 0 {
		destExtensionsDir := filepath.Join(pluginDir, extensionsSubdir)
		if err := os.MkdirAll(destExtensionsDir, 0o755); err != nil {
			return nil, errors.Wrap(err, "failed to create extensions directory")
		}
		for _, extension := range extensions {
			name, err := i.installExtension(extension, destExtensionsDir)
			if err != nil {
				return nil, errors.Wrapf(err, "failed to install extension %s", extension)
			}
			result.Extensions = append(result.Extensions, name)
		}
	}

	if i.global {
		for _, command := range pluginCommands(tempDir) {
			dest := filepath.Join(pluginDir, commandsSubdir, filepath.Base(command.Path))
			if err := i.copyFile(command.Path, dest); err != nil {
				return nil, errors.Wrapf(err, "failed to install command %s", command.Name)
			}
			result.Commands = append(result.Commands, command.Name)
		}
	}

	if len(result.Skills) == 0 && len(result.Recipes) == 0 && len(result.Extensions) == 0 && len(result.Commands) == 0 {
		os.RemoveAll(pluginDir)
		return nil, ErrNoPlugins
	}

	return result, nil
}

func (i *Installer) findSkills(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var skills []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillPath := filepath.Join(dir, entry.Name())
		if _, err := os.Stat(filepath.Join(skillPath, skillFileName)); err == nil {
			skills = append(skills, skillPath)
		}
	}
	return skills, nil
}

func (i *Installer) findRecipes(dir string) ([]string, error) {
	var recipes []string

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
			recipes = append(recipes, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return recipes, nil
}

func (i *Installer) findExtensions(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var extensions []string
	for _, entry := range entries {
		entryPath := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if nestedExtensionName(entryPath, entry.Name()) != "" {
				extensions = append(extensions, entryPath)
			}
			continue
		}
		if directExtensionName(entry) != "" {
			extensions = append(extensions, entryPath)
		}
	}
	return extensions, nil
}

func (i *Installer) installExtension(srcPath, destExtensionsDir string) (string, error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		name := filepath.Base(srcPath)
		return name, i.copyDir(srcPath, filepath.Join(destExtensionsDir, name))
	}
	name := strings.TrimPrefix(filepath.Base(srcPath), "kodelet-extension-")
	return name, i.copyFile(srcPath, filepath.Join(destExtensionsDir, filepath.Base(srcPath)))
}

func (i *Installer) installRecipe(srcPath, recipesRoot, destRecipesDir string) error {
	relPath, err := filepath.Rel(recipesRoot, srcPath)
	if err != nil {
		return err
	}

	destPath := filepath.Join(destRecipesDir, relPath)

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	return i.copyFile(srcPath, destPath)
}

// CheckExisting reports a repository that is already installed, unless the
// installer may overwrite it.
func (i *Installer) CheckExisting(repo string) error {
	path := filepath.Join(i.targetDir, pluginsSubdir, repoToPluginName(repo))
	if _, err := os.Stat(path); err == nil && !i.force {
		return errors.Errorf("plugin already exists at %s (use --force to overwrite)", path)
	}
	return nil
}

func (i *Installer) copyDir(src, dst string) error {
	if i.force {
		os.RemoveAll(dst)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		relPath, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}

		destPath := filepath.Join(dst, relPath)

		if info.IsDir() {
			return os.MkdirAll(destPath, info.Mode())
		}

		return i.copyFile(path, destPath)
	})
}

func (i *Installer) copyFile(src, dst string) error {
	if i.force {
		os.Remove(dst)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	srcInfo, err := srcFile.Stat()
	if err != nil {
		return err
	}

	dstFile, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, srcInfo.Mode())
	if err != nil {
		return err
	}
	defer dstFile.Close()

	_, err = io.Copy(dstFile, srcFile)
	return err
}

// Remover handles plugin removal
type Remover struct {
	global  bool
	baseDir string
}

// NewRemover creates a new plugin remover
func NewRemover(opts ...InstallerOption) (*Remover, error) {
	i := &Installer{}
	for _, opt := range opts {
		opt(i)
	}

	r := &Remover{
		global: i.global,
	}

	if r.global {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return nil, errors.Wrap(err, "failed to get home directory")
		}
		r.baseDir = filepath.Join(homeDir, kodeletDir)
	} else {
		r.baseDir = kodeletDir
	}

	return r, nil
}

// ErrNotInstalled means that a plugin is not in the directory it was looked for in.
var ErrNotInstalled = errors.New("plugin not found")

// Remove removes a plugin by name
// Accepts both "org/repo" format (converted to "org@repo") and direct "org@repo" format
func (r *Remover) Remove(name string) error {
	// Convert org/repo to org@repo if needed
	pluginName := name
	if strings.Contains(name, "/") {
		pluginName = repoToPluginName(name)
	}

	pluginPath := filepath.Join(r.baseDir, pluginsSubdir, pluginName)

	if _, err := os.Stat(pluginPath); os.IsNotExist(err) {
		return errors.WithStack(ErrNotInstalled)
	}

	if err := os.RemoveAll(pluginPath); err != nil {
		return errors.Wrap(err, "failed to remove plugin")
	}

	return nil
}

// PluginNameToUserFacing converts "org@repo" directory format to "org/repo" user-facing format.
func PluginNameToUserFacing(pluginName string) string {
	return strings.Replace(pluginName, "@", "/", 1)
}

// ListPlugins returns all installed plugin names in "org/repo" user-facing format.
func (r *Remover) ListPlugins() ([]string, error) {
	pluginsDir := filepath.Join(r.baseDir, pluginsSubdir)

	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var plugins []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		pluginPath := filepath.Join(pluginsDir, entry.Name())
		hasSkills := false
		hasRecipes := false
		hasExtensions := false

		if _, err := os.Stat(filepath.Join(pluginPath, skillsSubdir)); err == nil {
			hasSkills = true
		}
		if _, err := os.Stat(filepath.Join(pluginPath, recipesSubdir)); err == nil {
			hasRecipes = true
		}
		if _, err := os.Stat(filepath.Join(pluginPath, extensionsSubdir)); err == nil {
			hasExtensions = true
		}

		if hasSkills || hasRecipes || hasExtensions || (r.global && len(pluginCommands(pluginPath)) > 0) {
			// Convert org@repo to org/repo for user-facing output
			plugins = append(plugins, PluginNameToUserFacing(entry.Name()))
		}
	}

	return plugins, nil
}

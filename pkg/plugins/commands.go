package plugins

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const commandsSubdir = "commands"

var commandName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// Command is an executable CLI command, not an in-chat slash command.
type Command struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Commands only looks in user-global plugins. A checkout must not be able
// to turn a prompt into a local executable just by changing the working directory.
func (d *Discovery) Commands() []Command {
	dir := filepath.Join(d.homeDir, kodeletDir, pluginsSubdir)
	if !filepath.IsAbs(dir) {
		return nil
	}
	entries, _ := os.ReadDir(dir)
	var commands []Command
	for _, entry := range entries {
		if entry.IsDir() {
			commands = append(commands, pluginCommands(filepath.Join(dir, entry.Name()))...)
		}
	}
	return commands
}

func pluginCommands(pluginDir string) []Command {
	dir := filepath.Join(pluginDir, commandsSubdir)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil
	}
	entries, _ := os.ReadDir(dir)
	var commands []Command
	for _, entry := range entries {
		name := strings.TrimPrefix(entry.Name(), "kodelet-command-")
		if entry.Type().IsRegular() && commandName.MatchString(name) && IsExecutableFile(entry) {
			commands = append(commands, Command{Name: name, Path: filepath.Join(dir, entry.Name())})
		}
	}
	return commands
}

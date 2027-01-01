package extensions

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/osutil"
)

// WorkspaceRPCError is a safe failure code, never extension diagnostics or data.
type WorkspaceRPCError string

func (e WorkspaceRPCError) Error() string { return string(e) }

const (
	RPCUnavailable  WorkspaceRPCError = "unavailable"
	RPCForbidden    WorkspaceRPCError = "forbidden"
	RPCIncompatible WorkspaceRPCError = "incompatible"
	RPCInvalidInput WorkspaceRPCError = "invalid_input"
	RPCTooLarge     WorkspaceRPCError = "too_large"
	RPCFailed       WorkspaceRPCError = "failed"
)

var workspaceExtensionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*@[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)

// WorkspaceExtension is an authorized installation snapshot. Only the runner's
// own configuration is retained, never a config map merged with a repository.
type WorkspaceExtension struct {
	extension Extension
	file      os.FileInfo
	config    map[string]any
	policy    [2]workspacePolicy
	cwd       string
}

type workspacePolicy struct {
	allow, deny []string
}

// ResolveWorkspaceExtension deliberately does not use normal discovery
// precedence: an RPC binding names exactly one global plugin installation.
func ResolveWorkspaceExtension(id, cwd string, trusted, effective Config) (*WorkspaceExtension, error) {
	if !workspaceExtensionID.MatchString(id) || !trusted.Enabled || !effective.Enabled {
		return nil, RPCForbidden
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, RPCUnavailable
	}
	installation := filepath.Join(home, ".kodelet")
	base, err := filepath.EvalSymlinks(installation)
	if err != nil {
		return nil, RPCUnavailable
	}
	prefix, _, _ := strings.Cut(id, "/")
	plugins := filepath.Join(base, "plugins")
	for _, root := range pluginExtensionRoots(plugins, SourceKindGlobalPlugin) {
		if root.PluginPrefix != prefix {
			continue
		}
		// Neither the package nor its extensions root may redirect discovery.
		if dir, err := filepath.EvalSymlinks(root.Dir); err != nil || dir != root.Dir {
			return nil, RPCForbidden
		}
		installed, err := (&Discovery{}).discoverRoot(root)
		if err != nil {
			return nil, RPCUnavailable
		}
		var selected Extension
		for _, ext := range installed {
			if ext.ID != id {
				continue
			}
			if selected.ID != "" {
				return nil, RPCIncompatible
			}
			selected = ext
		}
		if selected.ID == "" {
			return nil, RPCUnavailable
		}
		executable, err := filepath.EvalSymlinks(selected.ExecPath)
		if err != nil {
			return nil, RPCUnavailable
		}
		rel, err := filepath.Rel(filepath.Dir(root.Dir), executable)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, RPCForbidden
		}
		resolved := selected
		resolved.ExecPath = osutil.CanonicalizePath(executable)
		snapshot := &WorkspaceExtension{
			extension: resolved,
			cwd:       cwd,
			config:    trusted.Config[strings.ToLower(id)],
		}
		for i, config := range []Config{trusted, effective} {
			allow := workspaceMatcher(config.Allow, cwd, installation, base)
			deny := workspaceMatcher(config.Deny, cwd, installation, base)
			if !allow.allows(selected) || deny.matches(selected) || deny.matches(resolved) {
				return nil, RPCForbidden
			}
			snapshot.policy[i] = workspacePolicy{config.Allow, config.Deny}
		}
		snapshot.file, err = os.Stat(resolved.ExecPath)
		if err != nil || !snapshot.file.Mode().IsRegular() || snapshot.file.Mode().Perm()&0o111 == 0 {
			return nil, RPCUnavailable
		}
		return snapshot, nil
	}
	return nil, RPCUnavailable
}

// Ordinary discovery uses the spelling under HOME. Also match that spelling
// against the verified root, without resolving arbitrary policy paths or
// collapsing a symlinked entry point into its executable for allow checks.
func workspaceMatcher(patterns []string, cwd, installation, base string) matcher {
	m := newMatcher(patterns, cwd)
	installation = osutil.CanonicalizePath(installation)
	base = osutil.CanonicalizePath(base)
	if installation != base {
		for path := range m.paths {
			if rel, ok := strings.CutPrefix(path, installation+string(filepath.Separator)); ok {
				m.paths[filepath.Join(base, rel)] = struct{}{}
			}
		}
	}
	return m
}

// Matches determines whether a previously initialized process can be reused.
func (s *WorkspaceExtension) Matches(other *WorkspaceExtension) bool {
	return other != nil && s.extension == other.extension && s.cwd == other.cwd &&
		os.SameFile(s.file, other.file) && s.file.ModTime().Equal(other.file.ModTime()) &&
		s.file.Size() == other.file.Size() && s.file.Mode() == other.file.Mode() &&
		reflect.DeepEqual(s.config, other.config) && reflect.DeepEqual(s.policy, other.policy)
}

// Package webplugins manages trusted Web UI bundles and separately approved
// plugin services. Only the browser runs the UI bundle.
package webplugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	stderrors "errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/pkg/pageerrors"
	"github.com/pkg/errors"
)

const (
	maxManifestBytes = 16 << 10
	MaxBundleBytes   = 4 << 20
	MaxServerBytes   = 4 << 20
	serverScript     = "server.mjs"
)

var (
	pluginName        = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	methodName        = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,127}$`)
	extensionID       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*@[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	repoName          = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9.-]*/)?[A-Za-z0-9][A-Za-z0-9_-]*/[A-Za-z0-9._-]+$`)
	commitID          = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	ErrBundleTooLarge = errors.New("index.js exceeds 4 MiB")
	ErrServerTooLarge = errors.New("server.mjs exceeds 4 MiB")

	// Null must not become a missing service or an empty argv entry.
	strictPluginJSON = json.JoinOptions(
		json.RejectUnknownMembers(true),
		json.WithUnmarshalers(json.UnmarshalFromFunc(func(d *jsontext.Decoder, _ any) error {
			if d.PeekKind() == 'n' {
				return errors.New("web plugin fields must not be null")
			}
			return stderrors.ErrUnsupported
		})),
	)
)

// InvalidError describes bad input without including any uploaded code.
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

// ServiceConfig describes a separately trusted plugin service. HTTP connection
// details are configured on the daemon, never in the manifest.
type ServiceConfig struct {
	Transport string   `json:"transport"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
}

// UnmarshalJSON bounds arguments before allocating the slice and distinguishes
// an omitted command from an explicit empty command on HTTP.
func (s *ServiceConfig) UnmarshalJSON(data []byte) error {
	if len(data) > maxManifestBytes {
		return errors.New("web plugin service exceeds 16 KiB")
	}
	var wire struct {
		Transport string   `json:"transport"`
		Command   *string  `json:"command"`
		Args      []string `json:"args"`
	}
	if err := json.Unmarshal(data, &wire, strictPluginJSON); err != nil {
		return err
	}
	if wire.Transport == "http" && wire.Command != nil {
		return errors.New("http service must not specify command")
	}
	*s = ServiceConfig{Transport: wire.Transport, Args: wire.Args}
	if wire.Command != nil {
		s.Command = *wire.Command
	}
	return nil
}

// RunnerRPC binds the installation to a single global runner plugin. It cannot
// name an executable path or make a tool callable from the browser.
type RunnerRPC struct {
	Extension string   `json:"extension"`
	Version   int      `json:"version"`
	Methods   []string `json:"methods"`
}

// ValidMethod is shared by plugin services and runner RPC.
func ValidMethod(name string) bool {
	return methodName.MatchString(name) && !strings.HasPrefix(name, "rpc.")
}

func (b RunnerRPC) validate() error {
	if !extensionID.MatchString(b.Extension) {
		return InvalidError("runnerRpc.extension must name a global plugin extension (owner@repo/name)")
	}
	if b.Version <= 0 || len(b.Methods) == 0 {
		return InvalidError("runnerRpc requires a positive version and a nonempty methods list")
	}
	seen := make(map[string]bool)
	for _, method := range b.Methods {
		if !ValidMethod(method) || seen[method] {
			return InvalidError("runnerRpc methods must be valid, unique method names")
		}
		seen[method] = true
	}
	return nil
}

// Manifest is the installed part of plugin.json. Build settings stay on the client.
type Manifest struct {
	Name       string         `json:"name"`
	APIVersion int            `json:"apiVersion"`
	Service    *ServiceConfig `json:"service,omitempty"`
	RunnerRPC  *RunnerRPC     `json:"runnerRpc,omitempty"`
}

// Source records the GitHub repository that a plugin was installed from.
type Source struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
}

// IsRepo reports whether a name has the form owner/repo or host/owner/repo.
func IsRepo(name string) bool {
	return repoName.MatchString(name)
}

func (s *Source) validate() error {
	if s != nil && (!IsRepo(s.Repo) || !commitID.MatchString(s.Commit)) {
		return InvalidError("web plugin source must have an owner/repo name and a full commit ID")
	}
	return nil
}

// from ignores the commit: a newer one is an update. GitHub ignores case.
func (s *Source) from(other *Source) bool {
	if s == nil || other == nil {
		return s == other
	}
	return strings.EqualFold(s.Repo, other.Repo)
}

func (s *Source) String() string {
	if s == nil {
		return "a folder"
	}
	return s.Repo + "@" + s.Commit[:min(7, len(s.Commit))]
}

type InstallRequest struct {
	Trust          bool     `json:"trust"`
	TrustService   bool     `json:"trustService,omitempty"`
	TrustRunnerRPC bool     `json:"trustRunnerRpc,omitempty"`
	Manifest       Manifest `json:"manifest"`
	Bundle         []byte   `json:"bundle"`
	Server         []byte   `json:"server,omitempty"`
	Source         *Source  `json:"source,omitempty"`
	// Force replaces a plugin of the same name from another source.
	Force bool `json:"force,omitempty"`
}

func (r *InstallRequest) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	type wire InstallRequest
	return json.UnmarshalDecode(d, (*wire)(r), strictPluginJSON)
}

// Plugin describes a version of a plugin. Service configuration is admin-only.
type Plugin struct {
	Manifest
	Digest string `json:"digest"`
}

// Installation is a registered plugin. Its source is nil if it came from a folder.
type Installation struct {
	Plugin
	Enabled bool    `json:"enabled"`
	Source  *Source `json:"source,omitempty"`
	// Errors says why this version failed on users' pages since the server started.
	Errors []pageerrors.Report `json:"errors,omitempty"`
}

func ValidateName(name string) error {
	if !pluginName.MatchString(name) {
		return InvalidError("web plugin name must match [a-z][a-z0-9-]{0,63}")
	}
	return nil
}

func (m Manifest) validate() error {
	if err := ValidateName(m.Name); err != nil {
		return err
	}
	if m.APIVersion != 1 {
		return InvalidError("web plugin apiVersion must be 1")
	}
	// Bound direct API uploads, not just the CLI's plugin.json read.
	data, err := json.Marshal(m)
	if err != nil || len(data) > maxManifestBytes {
		return InvalidError("web plugin manifest must be valid UTF-8 JSON of at most 16 KiB")
	}
	if m.RunnerRPC != nil {
		if err := m.RunnerRPC.validate(); err != nil {
			return err
		}
	}
	s := m.Service
	if s == nil {
		return nil
	}
	switch s.Transport {
	case "http":
		if s.Command != "" || s.Args != nil {
			return InvalidError("http service must not specify command or args")
		}
	case "stdio":
		if strings.TrimSpace(s.Command) == "" || strings.ContainsRune(s.Command, 0) {
			return InvalidError("stdio service requires a nonempty command without NUL bytes")
		}
		for _, arg := range s.Args {
			if strings.ContainsRune(arg, 0) {
				return InvalidError("stdio service args must not contain NUL bytes")
			}
		}
	default:
		return InvalidError("web plugin service transport must be stdio or http")
	}
	return nil
}

func (m Manifest) hasServerScript() bool {
	return m.Service != nil && m.Service.Transport == "stdio" && slices.Contains(m.Service.Args, serverScript)
}

func (r InstallRequest) validate() error {
	if !r.Trust {
		return InvalidError("trust must be true: web plugins run with every signed-in user's privileges")
	}
	if err := r.Manifest.validate(); err != nil {
		return err
	}
	if r.Manifest.Service != nil && !r.TrustService {
		return InvalidError("trustService must be true: web plugin services require separate approval")
	}
	if r.Manifest.RunnerRPC != nil && !r.TrustRunnerRPC {
		return InvalidError("trustRunnerRpc must be true: review the extension and its methods first")
	}
	if err := r.Source.validate(); err != nil {
		return err
	}
	return r.Manifest.validateFiles(r.Bundle, r.Server)
}

func (m Manifest) validateFiles(bundle, server []byte) error {
	if len(bundle) > MaxBundleBytes {
		return ErrBundleTooLarge
	}
	if len(bundle) == 0 || !utf8.Valid(bundle) {
		return InvalidError("index.js must be nonempty UTF-8 JavaScript")
	}
	if len(server) > MaxServerBytes {
		return ErrServerTooLarge
	}
	if m.hasServerScript() {
		if len(server) == 0 || !utf8.Valid(server) {
			return InvalidError("server.mjs must be nonempty UTF-8 JavaScript")
		}
	} else if server != nil {
		return InvalidError("server upload requires a stdio service with a server.mjs argument")
	}
	return nil
}

func digest(bundle []byte) string {
	sum := sha256.Sum256(bundle)
	return hex.EncodeToString(sum[:])
}

func (m Manifest) versionDigest(bundle, server []byte) (string, error) {
	if m.Service == nil && m.RunnerRPC == nil {
		return digest(bundle), nil
	}
	config, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	// The prefix cannot start a legacy UTF-8 bundle. Fixed-width hashes keep
	// the file boundaries unambiguous; the manifest has only ordered fields.
	return digest([]byte("\xffkodelet-service-v1:" + digest(bundle) + digest(server) + string(config))), nil
}

// Approve covers exactly the capabilities reviewed with this installation.
func (r *InstallRequest) Approve() {
	r.Trust = true
	r.TrustService = r.Manifest.Service != nil
	r.TrustRunnerRPC = r.Manifest.RunnerRPC != nil
}

// RunnerRPCSummary lists all approved methods, including in noninteractive reviews.
func (m Manifest) RunnerRPCSummary() string {
	if m.RunnerRPC == nil {
		return ""
	}
	b := m.RunnerRPC
	return fmt.Sprintf("Runner RPC: %s v%d (%s)", b.Extension, b.Version, strings.Join(b.Methods, ", "))
}

// ServiceSummary says what a plugin's service does on the server, or is empty
// without one. It quotes the command, since the manifest is untrusted.
func (m Manifest) ServiceSummary() string {
	switch {
	case m.Service == nil:
		return ""
	case m.Service.Transport == "http":
		return "sends calls to the HTTP service configured on the server"
	}
	command := strings.Join(append([]string{m.Service.Command}, m.Service.Args...), " ")
	return fmt.Sprintf("runs %+q on the server as the Kodelet user", command)
}

// ReadDirectory reads a plugin on the installing client for review, without
// building it or running any of it. It never reads paths from the service's command
// or its arguments.
func ReadDirectory(path string) (*Package, error) {
	if path == "" {
		return nil, errors.New("web plugin directory is required")
	}
	dir, err := openDirectory(path)
	if err != nil {
		return nil, errors.Wrap(err, "cannot open web plugin directory")
	}
	defer dir.Close()
	data, err := readFile(dir, "plugin.json", maxManifestBytes)
	if err != nil {
		return nil, errors.Wrap(err, "cannot read plugin.json")
	}
	var file struct {
		Manifest
		Build *Build `json:"build"`
	}
	if err := json.Unmarshal(data, &file, strictPluginJSON); err != nil {
		return nil, errors.Wrap(err, "invalid plugin.json")
	}
	if err := file.validate(); err != nil {
		return nil, err
	}
	p := &Package{InstallRequest: InstallRequest{Manifest: file.Manifest}, Build: file.Build, dir: path}
	if p.Build != nil {
		return p, p.Build.validate(path, p.Manifest)
	}
	return p, p.readBundles(path)
}

// readBundles reads the built index.js and any server.mjs.
func (r *InstallRequest) readBundles(path string) error {
	dir, err := openDirectory(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	if r.Bundle, err = readFile(dir, "index.js", MaxBundleBytes); err != nil {
		return errors.Wrap(err, "cannot read index.js")
	}
	if r.Manifest.hasServerScript() {
		if r.Server, err = readFile(dir, serverScript, MaxServerBytes); err != nil {
			return errors.Wrap(err, "cannot read server.mjs")
		}
	}
	return r.Manifest.validateFiles(r.Bundle, r.Server)
}

// Package webplugins manages trusted Web UI bundles and separately approved
// plugin services. Only the browser runs the UI bundle.
package webplugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	stderrors "errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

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
	ErrBundleTooLarge = errors.New("index.js exceeds 4 MiB")
	ErrServerTooLarge = errors.New("server.mjs exceeds 4 MiB")

	// JSON null must not silently become a missing service or an empty argv entry.
	rejectNull = json.WithUnmarshalers(json.UnmarshalFromFunc(func(d *jsontext.Decoder, _ any) error {
		if d.PeekKind() == 'n' {
			return errors.New("web plugin fields must not be null")
		}
		return stderrors.ErrUnsupported
	}))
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
	if err := json.Unmarshal(data, &wire, json.RejectUnknownMembers(true), rejectNull); err != nil {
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

// Manifest is the complete plugin.json format.
type Manifest struct {
	Name       string         `json:"name"`
	APIVersion int            `json:"apiVersion"`
	Service    *ServiceConfig `json:"service,omitempty"`
}

type InstallRequest struct {
	Trust        bool     `json:"trust"`
	TrustService bool     `json:"trustService,omitempty"`
	Manifest     Manifest `json:"manifest"`
	Bundle       []byte   `json:"bundle"`
	Server       []byte   `json:"server,omitempty"`
}

func (r *InstallRequest) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	type wire InstallRequest
	return json.UnmarshalDecode(d, (*wire)(r), json.RejectUnknownMembers(true), rejectNull)
}

// Plugin describes a version of a plugin. Service configuration is admin-only.
type Plugin struct {
	Manifest
	Digest string `json:"digest"`
}

type Installation struct {
	Plugin
	Enabled bool `json:"enabled"`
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
	// Also bound direct API uploads, not just the CLI's plugin.json read.
	data, err := json.Marshal(m)
	if err != nil || len(data) > maxManifestBytes {
		return InvalidError("web plugin manifest must be valid UTF-8 JSON of at most 16 KiB")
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
	if m.Service == nil {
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

// ReadDirectory reads a UI-only plugin on the installing client.
func ReadDirectory(path string, trust bool) (InstallRequest, error) {
	return ReadDirectoryWithService(path, trust, false)
}

// ReadDirectoryWithService reads only fixed filenames, never arbitrary paths
// from the command or its arguments.
func ReadDirectoryWithService(path string, trust, trustService bool) (InstallRequest, error) {
	if !trust {
		return InstallRequest{}, errors.New("review the plugin and pass --trust: it runs with every signed-in user's privileges")
	}
	if path == "" {
		return InstallRequest{}, errors.New("web plugin directory is required")
	}
	dir, err := openDirectory(path)
	if err != nil {
		return InstallRequest{}, errors.Wrap(err, "cannot open web plugin directory")
	}
	defer dir.Close()
	data, err := readFile(dir, "plugin.json", maxManifestBytes)
	if err != nil {
		return InstallRequest{}, errors.Wrap(err, "cannot read plugin.json")
	}
	request := InstallRequest{Trust: trust, TrustService: trustService}
	if err := json.Unmarshal(data, &request.Manifest, json.RejectUnknownMembers(true), rejectNull); err != nil {
		return InstallRequest{}, errors.Wrap(err, "invalid plugin.json")
	}
	if err := request.Manifest.validate(); err != nil {
		return InstallRequest{}, err
	}
	if request.Manifest.Service != nil && !trustService {
		return InstallRequest{}, errors.New("review the service and pass --trust-service in addition to --trust")
	}
	request.Bundle, err = readFile(dir, "index.js", MaxBundleBytes)
	if err != nil {
		return InstallRequest{}, errors.Wrap(err, "cannot read index.js")
	}
	if request.Manifest.hasServerScript() {
		request.Server, err = readFile(dir, serverScript, MaxServerBytes)
		if err != nil {
			return InstallRequest{}, errors.Wrap(err, "cannot read server.mjs")
		}
	}
	if err := request.Manifest.validateFiles(request.Bundle, request.Server); err != nil {
		return InstallRequest{}, err
	}
	return request, nil
}

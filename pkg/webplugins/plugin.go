// Package webplugins handles trusted, prebuilt JavaScript for the Web UI.
// The daemon stores and serves bytes; it never builds or evaluates them.
package webplugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"regexp"
	"unicode/utf8"

	"github.com/pkg/errors"
)

const (
	maxManifestBytes = 16 << 10
	MaxBundleBytes   = 4 << 20
)

var (
	pluginName        = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	ErrBundleTooLarge = errors.New("index.js exceeds 4 MiB")
)

// InvalidError describes bad input without including any uploaded code.
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

// Manifest is the complete plugin.json format. There are no path fields.
type Manifest struct {
	Name       string `json:"name"`
	APIVersion int    `json:"apiVersion"`
}

type InstallRequest struct {
	Trust    bool     `json:"trust"`
	Manifest Manifest `json:"manifest"`
	Bundle   []byte   `json:"bundle"`
}

// Plugin is the public descriptor; only administrators see installation state.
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
	return nil
}

func (r InstallRequest) validate() error {
	if !r.Trust {
		return InvalidError("trust must be true: web plugins run with every signed-in user's privileges")
	}
	if err := r.Manifest.validate(); err != nil {
		return err
	}
	if len(r.Bundle) > MaxBundleBytes {
		return ErrBundleTooLarge
	}
	if len(r.Bundle) == 0 || !utf8.Valid(r.Bundle) {
		return InvalidError("index.js must be nonempty UTF-8 JavaScript")
	}
	return nil
}

func digest(bundle []byte) string {
	sum := sha256.Sum256(bundle)
	return hex.EncodeToString(sum[:])
}

// ReadDirectory reads exactly two fixed files on the installing client.
func ReadDirectory(path string, trust bool) (InstallRequest, error) {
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
	request := InstallRequest{Trust: trust}
	if err := json.Unmarshal(data, &request.Manifest, json.RejectUnknownMembers(true)); err != nil {
		return InstallRequest{}, errors.Wrap(err, "invalid plugin.json")
	}
	request.Bundle, err = readFile(dir, "index.js", MaxBundleBytes)
	if err != nil {
		return InstallRequest{}, errors.Wrap(err, "cannot read index.js")
	}
	if err := request.validate(); err != nil {
		return InstallRequest{}, err
	}
	return request, nil
}

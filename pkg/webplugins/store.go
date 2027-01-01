package webplugins

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/pkg/errors"
	"golang.org/x/sys/unix"
)

const (
	registryFile     = "plugins.json"
	maxRegistryBytes = 1 << 20
)

var (
	validDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ErrNotFound = errors.New("web plugin not found")
)

// Store serializes registry changes on the daemon. Its zero value is ready to use.
type Store struct {
	mu    sync.RWMutex
	calls map[*runnerCall]struct{}
}

type runnerCall struct {
	name   string
	cancel context.CancelFunc
}

// cancelCalls runs under mu after a registry change has committed, even when
// the new installation has the same digest. No runner I/O occurs under mu.
func (s *Store) cancelCalls(name string) {
	for call := range s.calls {
		if call.name == name {
			call.cancel()
			delete(s.calls, call)
		}
	}
}

// Only the registry grants access to a bundle. Never discover plugins by
// scanning directories, including after an interrupted install.
type registry struct {
	dir     *os.File
	Plugins []Installation `json:"plugins"`
}

func openRegistry(create bool) (*registry, error) {
	path, err := convtypes.GetDefaultBasePath()
	if err != nil {
		return nil, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	base, err := openDirectory(path)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	if create {
		if err := unix.Mkdirat(int(base.Fd()), "web-plugins", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	dir, err := openAt(base, "web-plugins", os.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	r := &registry{dir: dir}
	if err := r.load(); err != nil {
		dir.Close()
		return nil, err
	}
	return r, nil
}

func (r *registry) load() error {
	data, err := readFile(r.dir, registryFile, maxRegistryBytes)
	if errors.Is(err, os.ErrNotExist) {
		r.Plugins = []Installation{}
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, r, strictPluginJSON); err != nil {
		return err
	}
	if r.Plugins == nil {
		return errors.New("expected an array of web plugins")
	}
	// Check filename components and the strictly sorted, unique keys used by lookup.
	for i, p := range r.Plugins {
		if p.validate() != nil || !validDigest.MatchString(p.Digest) || (i > 0 && r.Plugins[i-1].Name >= p.Name) {
			return errors.New("invalid web plugin registry")
		}
	}
	return nil
}

func (r *registry) save() error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > maxRegistryBytes {
		return errors.New("web plugin registry is full")
	}
	return replaceFile(r.dir, registryFile, data)
}

func (r *registry) lookup(name string) (int, bool) {
	return slices.BinarySearchFunc(r.Plugins, name, func(p Installation, name string) int {
		return strings.Compare(p.Name, name)
	})
}

func (p Installation) filename() string {
	return p.Name + "." + p.Digest + ".js"
}

func (p Installation) serverFilename() string {
	return p.Name + "." + p.Digest + ".mjs"
}

// Only remove versioned code, never the plugin's persistent data directory.
func (r *registry) removeFiles(p Installation) {
	fd := int(r.dir.Fd())
	_ = unix.Unlinkat(fd, p.filename(), 0)
	if p.hasServerScript() {
		_ = unix.Unlinkat(fd, p.serverFilename(), 0)
	}
}

func (s *Store) List() ([]Installation, error) {
	r, err := openRegistry(false)
	if errors.Is(err, os.ErrNotExist) {
		return []Installation{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer r.dir.Close()
	return r.Plugins, nil
}

// Install adds a plugin, enabled, or updates one without changing whether it is
// enabled. Replacing one from another source needs force.
func (s *Store) Install(request InstallRequest) (Installation, error) {
	if err := request.validate(); err != nil {
		return Installation{}, err
	}
	version, err := request.Manifest.versionDigest(request.Bundle, request.Server)
	if err != nil {
		return Installation{}, err
	}
	p := Installation{
		Plugin:  Plugin{Manifest: request.Manifest, Digest: version},
		Enabled: true,
		Source:  request.Source,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := openRegistry(true)
	if err != nil {
		return Installation{}, err
	}
	defer r.dir.Close()
	var old Installation
	if i, found := r.lookup(p.Name); found {
		old = r.Plugins[i]
		if !request.Force && !p.Source.from(old.Source) {
			return Installation{}, InvalidError(p.Name + " is already installed from " + old.Source.String() + "; use --force to replace it")
		}
		p.Enabled = old.Enabled
		r.Plugins[i] = p
	} else {
		r.Plugins = slices.Insert(r.Plugins, i, p)
	}
	// Publish both files before committing the registry rename. A same-version
	// reinstall shares the old filenames, so never unlink those on rollback.
	if err := replaceFile(r.dir, p.filename(), request.Bundle); err != nil {
		return Installation{}, err
	}
	if p.hasServerScript() {
		if err := replaceFile(r.dir, p.serverFilename(), request.Server); err != nil {
			if old.Digest != p.Digest {
				_ = unix.Unlinkat(int(r.dir.Fd()), p.filename(), 0)
			}
			return Installation{}, err
		}
	}
	if err := r.save(); err != nil {
		if old.Digest != p.Digest {
			r.removeFiles(p)
		}
		return Installation{}, err
	}
	if old.Digest != "" && old.Digest != p.Digest {
		r.removeFiles(old)
	}
	s.cancelCalls(p.Name)
	return p, nil
}

// openInstalled opens the registry at one plugin. The caller holds the store's
// lock and closes the directory.
func openInstalled(name string) (*registry, int, error) {
	if err := ValidateName(name); err != nil {
		return nil, 0, err
	}
	r, err := openRegistry(false)
	if err != nil {
		return nil, 0, err
	}
	i, found := r.lookup(name)
	if !found {
		r.dir.Close()
		return nil, 0, ErrNotFound
	}
	return r, i, nil
}

func (s *Store) SetEnabled(name string, enabled bool) (Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, i, err := openInstalled(name)
	if err != nil {
		return Installation{}, err
	}
	defer r.dir.Close()
	r.Plugins[i].Enabled = enabled
	if err := r.save(); err != nil {
		return Installation{}, err
	}
	if !enabled {
		s.cancelCalls(name)
	}
	return r.Plugins[i], nil
}

// Uninstall removes a plugin's registration and code but keeps its data, so that
// a later install can use it again.
func (s *Store) Uninstall(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, i, err := openInstalled(name)
	if err != nil {
		return err
	}
	defer r.dir.Close()
	p := r.Plugins[i]
	r.Plugins = slices.Delete(r.Plugins, i, i+1)
	if err := r.save(); err != nil {
		return err
	}
	s.cancelCalls(name)
	r.removeFiles(p)
	return nil
}

// DeleteData permanently deletes what a plugin's service saved. Uninstall the
// plugin and stop its service first.
func (s *Store) DeleteData(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := openRegistry(false)
	if err != nil {
		return err
	}
	defer r.dir.Close()
	// A root deletes links inside it without following them, and refuses to leave.
	root, err := os.OpenRoot(r.dir.Name())
	if err != nil {
		return err
	}
	defer root.Close()
	path := filepath.Join("data", name)
	if _, err := root.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	return root.RemoveAll(path)
}

func (s *Store) Bundle(name, wantDigest string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, p, err := openActive(name, wantDigest)
	if err != nil {
		return nil, err
	}
	defer r.dir.Close()
	return r.verifiedBundle(p)
}

// As with openInstalled, the caller holds the lock and closes the directory.
// Check the active version before granting access to any of its transports.
func openActive(name, wantDigest string) (*registry, Installation, error) {
	r, i, err := openInstalled(name)
	var invalid InvalidError
	if errors.Is(err, os.ErrNotExist) || errors.As(err, &invalid) {
		return nil, Installation{}, ErrNotFound
	}
	if err != nil {
		return nil, Installation{}, err
	}
	p := r.Plugins[i]
	if !p.Enabled || p.Digest != wantDigest {
		r.dir.Close()
		return nil, Installation{}, ErrNotFound
	}
	return r, p, nil
}

// All entry points verify the entire approved version, using only validated
// registry fields (never URL parts) for file access.
func (r *registry) verifiedBundle(p Installation) ([]byte, error) {
	bundle, err := readFile(r.dir, p.filename(), MaxBundleBytes)
	if err != nil {
		return nil, err
	}
	var server []byte
	if p.hasServerScript() {
		server, err = readFile(r.dir, p.serverFilename(), MaxServerBytes)
		if err != nil {
			return nil, err
		}
	}
	if err := p.validateFiles(bundle, server); err != nil {
		return nil, errors.New("invalid installed web plugin files")
	}
	version, err := p.versionDigest(bundle, server)
	if err != nil {
		return nil, err
	}
	if version != p.Digest {
		return nil, errors.New("web plugin digest mismatch")
	}
	return bundle, nil
}

// BeginRunnerCall resolves and tracks one method on the active installation
// atomically with respect to disable, uninstall and replacement. The caller
// supplies its request's cancel function and must defer the returned release.
func (s *Store) BeginRunnerCall(name, digest, method string, cancel context.CancelFunc) (Manifest, func(), error) {
	return s.beginRunnerAccess(name, digest, cancel, func(m Manifest) bool {
		return m.RunnerRPC.Allows(method)
	})
}

// BeginRunnerService holds the same installation live for a service request.
// Its individual methods must be checked as the service asks for them.
func (s *Store) BeginRunnerService(name, digest string, cancel context.CancelFunc) (Manifest, func(), error) {
	return s.beginRunnerAccess(name, digest, cancel, func(m Manifest) bool {
		return m.RunnerRPC != nil && m.Service != nil
	})
}

func (s *Store) beginRunnerAccess(name, digest string, cancel context.CancelFunc, allowed func(Manifest) bool) (Manifest, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, p, err := openActive(name, digest)
	if err != nil {
		return Manifest{}, nil, err
	}
	defer r.dir.Close()
	if !allowed(p.Manifest) {
		return Manifest{}, nil, ErrNotFound
	}
	if _, err := r.verifiedBundle(p); err != nil {
		return Manifest{}, nil, err
	}
	if s.calls == nil {
		s.calls = make(map[*runnerCall]struct{})
	}
	call := &runnerCall{name: name, cancel: cancel}
	s.calls[call] = struct{}{}
	return p.Manifest, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.calls, call)
	}, nil
}

// ResolveService returns the approved config, optional absolute script path,
// and private data directory. The caller coordinates use with updates/disable.
func (s *Store) ResolveService(name, wantDigest string) (ServiceConfig, string, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, p, err := openActive(name, wantDigest)
	if err != nil {
		return ServiceConfig{}, "", "", err
	}
	defer r.dir.Close()
	if p.Service == nil {
		return ServiceConfig{}, "", "", ErrNotFound
	}
	if _, err := r.verifiedBundle(p); err != nil {
		return ServiceConfig{}, "", "", err
	}
	data, err := privateDirectoryAt(r.dir, "data")
	if err != nil {
		return ServiceConfig{}, "", "", err
	}
	defer data.Close()
	dir, err := privateDirectoryAt(data, p.Name)
	if err != nil {
		return ServiceConfig{}, "", "", err
	}
	defer dir.Close()
	var script string
	if p.hasServerScript() {
		script = filepath.Join(r.dir.Name(), p.serverFilename())
	}
	return *p.Service, script, dir.Name(), nil
}

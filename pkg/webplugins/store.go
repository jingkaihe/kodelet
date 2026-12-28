package webplugins

import (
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
	// ErrInstalled means an installed plugin's service may be using its data.
	ErrInstalled = errors.New("web plugin is installed")
)

// UninstallRequest is the administrator's choice about the plugin's data.
type UninstallRequest struct {
	Purge bool `json:"purge,omitempty"`
}

// Removal reports what an uninstall did. Uninstalled is false when it only
// purged data that an earlier uninstall kept.
type Removal struct {
	Name        string `json:"name"`
	Uninstalled bool   `json:"uninstalled"`
	Data        string `json:"data,omitempty"` // "kept" or "deleted", if there was any
}

// Store serializes registry changes on the daemon. Its zero value is ready to use.
type Store struct {
	mu sync.RWMutex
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

// openRoot reopens the pinned directory by path, so check that it is the same one.
func (r *registry) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(r.dir.Name())
	if err != nil {
		return nil, err
	}
	pinned, err := r.dir.Stat()
	if err == nil {
		var reopened os.FileInfo
		if reopened, err = root.Stat("."); err == nil && !os.SameFile(pinned, reopened) {
			err = errors.New("web plugin directory changed")
		}
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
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

// Only remove versioned code, never the plugin's persistent data directory; see DeleteData.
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
	return p, nil
}

func (s *Store) Disable(name string) (Installation, error) {
	if err := ValidateName(name); err != nil {
		return Installation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := openRegistry(false)
	if err != nil {
		return Installation{}, err
	}
	defer r.dir.Close()
	i, found := r.lookup(name)
	if !found {
		return Installation{}, ErrNotFound
	}
	r.Plugins[i].Enabled = false
	return r.Plugins[i], r.save()
}

// Uninstall removes a plugin's registration and code, whether it is enabled or
// not. Its data stays until DeleteData, so a later install can use it again.
func (s *Store) Uninstall(name string) error {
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
	i, found := r.lookup(name)
	if !found {
		return ErrNotFound
	}
	p := r.Plugins[i]
	r.Plugins = slices.Delete(r.Plugins, i, i+1)
	if err := r.save(); err != nil {
		return err
	}
	r.removeFiles(p)
	return nil
}

// HasData reports whether a plugin's service has a data directory.
func (s *Store) HasData(name string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.withData(name, func(*registry, *os.Root, string) error { return nil })
}

// DeleteData permanently deletes an uninstalled plugin's data and reports
// whether there was any. The caller must first stop its service. No service can
// start meanwhile, because that needs a registration and the store's lock.
func (s *Store) DeleteData(name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.withData(name, func(r *registry, root *os.Root, path string) error {
		if _, installed := r.lookup(name); installed {
			return ErrInstalled
		}
		return root.RemoveAll(path)
	})
}

// withData calls use only if the plugin has data. The root confines every path
// to the plugin directory, even if a service left links behind. The caller holds
// the store's lock.
func (s *Store) withData(name string, use func(r *registry, root *os.Root, path string) error) (bool, error) {
	if err := ValidateName(name); err != nil {
		return false, err
	}
	r, err := openRegistry(false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer r.dir.Close()
	root, err := r.openRoot()
	if err != nil {
		return false, err
	}
	defer root.Close()
	path := filepath.Join("data", name)
	if _, err := root.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, use(r, root, path)
}

func (s *Store) Bundle(name, wantDigest string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, err := openRegistry(false)
	if err != nil {
		return nil, err
	}
	defer r.dir.Close()
	p, ok := r.active(name, wantDigest)
	if !ok {
		return nil, ErrNotFound
	}
	return r.verifiedBundle(p)
}

func (r *registry) active(name, wantDigest string) (Installation, bool) {
	i, found := r.lookup(name)
	if !found || !r.Plugins[i].Enabled || r.Plugins[i].Digest != wantDigest {
		return Installation{}, false
	}
	return r.Plugins[i], true
}

// Both entry points verify the entire approved version, using only validated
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

// ResolveService returns the approved config, optional absolute script path,
// and private data directory. The caller coordinates use with updates/disable.
func (s *Store) ResolveService(name, wantDigest string) (ServiceConfig, string, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, err := openRegistry(false)
	if errors.Is(err, os.ErrNotExist) {
		return ServiceConfig{}, "", "", ErrNotFound
	}
	if err != nil {
		return ServiceConfig{}, "", "", err
	}
	defer r.dir.Close()
	p, ok := r.active(name, wantDigest)
	if !ok || p.Service == nil {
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

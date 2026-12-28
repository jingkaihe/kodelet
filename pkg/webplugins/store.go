package webplugins

import (
	"encoding/json/v2"
	"os"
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
	mu sync.Mutex
}

// Only the registry grants access to a bundle. Never discover plugins by
// scanning directories, including after an interrupted install.
type registry struct {
	dir *os.File
	registryData
}

type registryData struct {
	Plugins []Installation `json:"plugins"`
}

func openRegistry(create bool) (*registry, error) {
	path, err := convtypes.GetDefaultBasePath()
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
	if err := json.Unmarshal(data, &r.registryData, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if r.Plugins == nil {
		return errors.New("expected an array of web plugins")
	}
	// Check filename components and the strictly sorted, unique keys used by lookup.
	for i, p := range r.Plugins {
		if p.Manifest.validate() != nil || !validDigest.MatchString(p.Digest) || (i > 0 && r.Plugins[i-1].Name >= p.Name) {
			return errors.New("invalid web plugin registry")
		}
	}
	return nil
}

func (r *registry) save() error {
	data, err := json.Marshal(r.registryData)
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
	p := Installation{
		Plugin:  Plugin{Manifest: request.Manifest, Digest: digest(request.Bundle)},
		Enabled: true,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := openRegistry(true)
	if err != nil {
		return Installation{}, err
	}
	defer r.dir.Close()
	// Publish the bytes first. The registry rename is the commit point, so
	// failure cannot replace the code served under the previous digest.
	if err := replaceFile(r.dir, p.filename(), request.Bundle); err != nil {
		return Installation{}, err
	}
	var old Installation
	if i, found := r.lookup(p.Name); found {
		old = r.Plugins[i]
		r.Plugins[i] = p
	} else {
		r.Plugins = slices.Insert(r.Plugins, i, p)
	}
	if err := r.save(); err != nil {
		if old.Digest != p.Digest {
			_ = unix.Unlinkat(int(r.dir.Fd()), p.filename(), 0)
		}
		return Installation{}, err
	}
	if old.Digest != "" && old.Digest != p.Digest {
		_ = unix.Unlinkat(int(r.dir.Fd()), old.filename(), 0)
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

func (s *Store) Bundle(name, wantDigest string) ([]byte, error) {
	r, err := openRegistry(false)
	if err != nil {
		return nil, err
	}
	defer r.dir.Close()
	i, found := r.lookup(name)
	if !found || !r.Plugins[i].Enabled || r.Plugins[i].Digest != wantDigest {
		return nil, ErrNotFound
	}
	// Use only validated registry fields for file access, never URL parts.
	data, err := readFile(r.dir, r.Plugins[i].filename(), MaxBundleBytes)
	if err != nil {
		return nil, err
	}
	if digest(data) != wantDigest {
		return nil, errors.New("web plugin digest mismatch")
	}
	return data, nil
}

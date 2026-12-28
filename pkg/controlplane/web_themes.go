package controlplane

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/pkg/errors"
	"gopkg.in/yaml.v3"
)

// Theme files supply data, not CSS. A font is a family already available
// to the browser, never a URL or a piece of a stylesheet.
type webTheme struct {
	ID     string            `json:"id" yaml:"-"`
	Label  string            `json:"label" yaml:"label"`
	Base   string            `json:"base" yaml:"base"`
	Colors map[string]string `json:"colors,omitempty" yaml:"colors"`
	Fonts  map[string]string `json:"fonts,omitempty" yaml:"fonts"`
}

var (
	webThemeID = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")
	webColor   = regexp.MustCompile("^#[0-9a-fA-F]{6}$")
	webFont    = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,79}$`)
	webBases   = []string{"kodelet", "kodelet-classic", "gruvbox-dark"}
	webColors  = []string{"background", "surface", "foreground", "accent", "onAccent", "muted", "link", "success", "warning", "error", "elevated", "border", "selection"}
)

func readWebTheme(dir, file string) (webTheme, error) {
	var theme webTheme
	id := strings.TrimSuffix(file, filepath.Ext(file))
	if !webThemeID.MatchString(id) || id == "system" || slices.Contains(webBases, id) {
		return theme, errors.New("invalid or reserved web theme name")
	}
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		return theme, err
	}
	defer f.Close()
	const maxBytes = 16 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return theme, err
	}
	if len(data) > maxBytes {
		return theme, errors.New("web themes cannot exceed 16 KiB")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&theme); err != nil {
		return theme, errors.Wrap(err, "invalid web theme")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return theme, errors.New("expected one YAML document")
	}
	theme.ID = id
	theme.Label = strings.TrimSpace(theme.Label)
	if theme.Label == "" {
		theme.Label = strings.ToUpper(id[:1]) + strings.ReplaceAll(id[1:], "-", " ")
	}
	if utf8.RuneCountInString(theme.Label) > 60 || strings.IndexFunc(theme.Label, unicode.IsControl) >= 0 {
		return theme, errors.New("label must be one line of up to 60 characters")
	}
	if !slices.Contains(webBases, theme.Base) {
		return theme, errors.Errorf("base must be one of %s", strings.Join(webBases, ", "))
	}
	for name, color := range theme.Colors {
		if !slices.Contains(webColors, name) || !webColor.MatchString(color) {
			return theme, errors.Errorf("unknown color or invalid #rrggbb value for %q", name)
		}
	}
	for name, family := range theme.Fonts {
		if (name != "body" && name != "heading" && name != "mono") || !webFont.MatchString(family) {
			return theme, errors.Errorf("unknown font or invalid family name for %q", name)
		}
	}
	return theme, nil
}

func (s *Server) handleWebThemes(w http.ResponseWriter, r *http.Request) {
	base, err := convtypes.GetDefaultBasePath()
	if err != nil {
		s.writeErrorResponse(w, http.StatusInternalServerError, "cannot locate web themes", err)
		return
	}
	dir := filepath.Join(base, "web-themes")
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.writeErrorResponse(w, http.StatusInternalServerError, "cannot list web themes", err)
		return
	}
	themes := []webTheme{}
	for _, file := range files {
		ext := filepath.Ext(file.Name())
		if !file.Type().IsRegular() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		theme, err := readWebTheme(dir, file.Name())
		if err != nil {
			logger.G(r.Context()).WithError(err).WithField("file", file.Name()).Warn("ignoring web theme")
			continue
		}
		// ReadDir sorts file names: .yaml takes priority over .yml.
		if len(themes) == 0 || themes[len(themes)-1].ID != theme.ID {
			themes = append(themes, theme)
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	s.writeJSONResponse(w, map[string]any{"themes": themes})
}

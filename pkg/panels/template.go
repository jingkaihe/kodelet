package panels

import (
	"database/sql/driver"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/pkg/errors"
)

// Icons are the icons a panel can have in the Web UI.
var Icons = []string{
	"board", "calendar", "chart", "checklist", "code", "database", "diagram", "document",
	"flask", "image", "list", "map", "note", "panel", "table", "timeline",
}

var namePattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")

// ValidName reports whether a panel or a collection can have this name.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// Template is a panel that an extension offers for projects to copy.
type Template struct {
	ID          string       `json:"-"` // Set by the host: <extension>/<name>.
	Name        string       `json:"name"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Icon        string       `json:"icon,omitempty"`
	Sites       []string     `json:"sites,omitempty"`
	HTML        string       `json:"html"`
	Collections []Collection `json:"collections,omitempty"`
	Sidebar     *Sidebar     `json:"sidebar,omitempty"`
}

// Sidebar describes a panel's section of the project sidebar. Label and
// Where refer to top-level fields of items in Collection.
type Sidebar struct {
	Title      string         `json:"title"`
	Collection string         `json:"collection"`
	Label      string         `json:"label"`
	Where      map[string]any `json:"where,omitempty"`
}

// Validate checks the optional section both when offered and when published.
func (s *Sidebar) Validate() error {
	switch {
	case s == nil:
		return nil
	case strings.TrimSpace(s.Title) == "" || utf8.RuneCountInString(s.Title) > 60:
		return errors.New("a sidebar title must have 1 to 60 characters")
	case !ValidName(s.Collection):
		return errors.Errorf("%q is not a valid sidebar collection name", s.Collection)
	case strings.TrimSpace(s.Label) == "" || utf8.RuneCountInString(s.Label) > 80:
		return errors.New("a sidebar label must be a field name of 1 to 80 characters")
	}
	return nil
}

// Scan reads a section from a saved panel version.
func (s *Sidebar) Scan(value any) error {
	text, _ := value.(string)
	return errors.Wrap(json.Unmarshal([]byte(text), s), "failed to read a panel's sidebar")
}

// Value stores the section as JSON alongside the panel document.
func (s Sidebar) Value() (driver.Value, error) {
	encoded, err := json.Marshal(s)
	return string(encoded), err
}

// Collection defines the items that a panel needs.
type Collection struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"schema"`
}

// Validate reports why a project could not publish the panel.
func (t Template) Validate() error {
	switch {
	case !ValidName(t.Name):
		return errors.New("a panel's name can have up to 63 lowercase letters, numbers and dashes")
	case strings.TrimSpace(t.Title) == "":
		return errors.New("a panel needs a title")
	case t.Icon != "" && !slices.Contains(Icons, t.Icon):
		return errors.Errorf("%q is not a panel icon; use one of %s", t.Icon, strings.Join(Icons, ", "))
	}
	for _, collection := range t.Collections {
		if !ValidName(collection.Name) || strings.TrimSpace(collection.Description) == "" || len(collection.Schema) == 0 {
			return errors.Errorf("the collection %q needs a valid name, a description and a schema", collection.Name)
		}
	}
	if _, err := NormalizeSites(t.Sites); err != nil {
		return err
	}
	if err := t.Sidebar.Validate(); err != nil {
		return err
	}
	return checkHTML([]byte(t.HTML))
}

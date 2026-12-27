package panels

import (
	"regexp"
	"slices"
	"strings"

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

// ReadyMade is a panel that an extension offers for projects to copy.
type ReadyMade struct {
	ID          string       `json:"-"` // Set by the host: <extension>/<name>.
	Name        string       `json:"name"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Icon        string       `json:"icon,omitempty"`
	Sites       []string     `json:"sites,omitempty"`
	HTML        string       `json:"html"`
	Collections []Collection `json:"collections,omitempty"`
}

// Collection defines the items that a panel needs.
type Collection struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"schema"`
}

// Validate reports why a project could not publish the panel.
func (p ReadyMade) Validate() error {
	switch {
	case !ValidName(p.Name):
		return errors.New("a panel's name can have up to 63 lowercase letters, numbers and dashes")
	case strings.TrimSpace(p.Title) == "":
		return errors.New("a panel needs a title")
	case p.Icon != "" && !slices.Contains(Icons, p.Icon):
		return errors.Errorf("%q is not a panel icon; use one of %s", p.Icon, strings.Join(Icons, ", "))
	}
	for _, collection := range p.Collections {
		if !ValidName(collection.Name) || strings.TrimSpace(collection.Description) == "" || len(collection.Schema) == 0 {
			return errors.Errorf("the collection %q needs a valid name, a description and a schema", collection.Name)
		}
	}
	if _, err := NormalizeSites(p.Sites); err != nil {
		return err
	}
	return checkHTML([]byte(p.HTML))
}

package projects

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/pkg/panels"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"
)

const (
	maxPanels        = 20
	maxPanelVersions = 20
	maxPanelTitle    = 60
	maxPanelNote     = 500
)

// maxPanelBytes bounds the compressed versions of a project's panels. Tests
// lower it.
var maxPanelBytes = 100 << 20

// ErrPanelNotFound reports an unknown panel.
var ErrPanelNotFound = errors.New("panel not found")

// Panel is a web page saved to a project. Its sites are those that its current
// version asks for, which it can reach only once a user approves them.
type Panel struct {
	ID            string          `db:"id" json:"id"`
	ProjectID     string          `db:"project_id" json:"project_id"`
	Name          string          `db:"name" json:"name"`
	Title         string          `db:"title" json:"title"`
	Icon          string          `db:"icon" json:"icon,omitempty"`
	Version       int64           `db:"version" json:"version"`
	Sites         siteList        `db:"sites_json" json:"sites"`
	Sidebar       *panels.Sidebar `db:"sidebar_json" json:"sidebar,omitempty"`
	ApprovedSites siteList        `db:"approved_sites_json" json:"approved_sites"`
	CreatedBy     string          `db:"created_by" json:"created_by"`
	UpdatedAt     time.Time       `db:"updated_at" json:"updated_at"`
}

// PanelVersion describes one published document.
type PanelVersion struct {
	Version   int64           `db:"version" json:"version"`
	Sites     siteList        `db:"sites_json" json:"sites"`
	Sidebar   *panels.Sidebar `db:"sidebar_json" json:"sidebar,omitempty"`
	Note      string          `db:"note" json:"note,omitempty"`
	CreatedBy string          `db:"created_by" json:"created_by"`
	CreatedAt time.Time       `db:"created_at" json:"created_at"`
}

// PanelSettings are what a user can change without publishing. Nil keeps the
// current value.
type PanelSettings struct {
	Title *string `json:"title,omitempty"`
	Icon  *string `json:"icon,omitempty"`
	// Position moves the panel among the project's others, counting from 0.
	Position *int `json:"position,omitempty"`
}

// siteList is stored as a JSON array.
type siteList []string

func (l *siteList) Scan(value any) error {
	text, _ := value.(string)
	return errors.Wrap(json.Unmarshal([]byte(text), (*[]string)(l)), "failed to read a panel's sites")
}

func (l siteList) Value() (driver.Value, error) {
	encoded, err := json.Marshal(append([]string{}, l...))
	return string(encoded), err
}

// UnapprovedSites are the sites that a user has not allowed yet.
func (p Panel) UnapprovedSites() []string { return p.sitesWhere(false) }

// UsableSites are the approved sites that the current version asks for.
func (p Panel) UsableSites() []string { return p.sitesWhere(true) }

func (p Panel) sitesWhere(approved bool) []string {
	return slices.DeleteFunc(slices.Clone([]string(p.Sites)), func(site string) bool {
		return slices.Contains(p.ApprovedSites, site) != approved
	})
}

// PanelError is a problem that a panel's current version reported to its users.
type PanelError struct {
	Message  string    `json:"message"`
	Count    int       `json:"count"`
	LastSeen time.Time `json:"last_seen"`
}

// PanelGetRequest and the types below carry the panel tools between a runner
// and the daemon. HTML is compressed; see panels.Compress.
type PanelGetRequest struct {
	Name    string `json:"name,omitempty"`
	Version int64  `json:"version,omitempty"`
	HTML    bool   `json:"html,omitempty"`
}

// PanelGetResult has either every panel, or one.
type PanelGetResult struct {
	Panels []Panel      `json:"panels,omitempty"`
	Panel  *Panel       `json:"panel,omitempty"`
	Errors []PanelError `json:"errors,omitempty"`
	HTML   []byte       `json:"html,omitempty"`
}

// PanelApplyRequest publishes a document from a file or an extension.
type PanelApplyRequest struct {
	Name    string   `json:"name"`
	Version int64    `json:"version,omitempty"`
	Title   *string  `json:"title,omitempty"`
	Icon    *string  `json:"icon,omitempty"`
	Sites   []string `json:"sites"`
	Note    string   `json:"note,omitempty"`
	HTML    []byte   `json:"html"`
	// Collections are created unless they exist.
	Collections []panels.Collection `json:"collections,omitempty"`
	// File edits keep the current section. Applying a template replaces it,
	// even when the new template no longer offers one.
	Sidebar      *panels.Sidebar `json:"sidebar,omitempty"`
	ClearSidebar bool            `json:"clear_sidebar,omitempty"`
}

// PanelApplyResult reports a published version.
type PanelApplyResult struct {
	Version        int64    `json:"version"`
	URL            string   `json:"url"`
	NeedsApproval  []string `json:"needs_approval"`
	NewCollections []string `json:"new_collections,omitempty"`
}

const selectPanels = `SELECT panel.id, panel.project_id, panel.name, panel.title, panel.icon, panel.version,
	panel.approved_sites_json, panel.updated_at, version.sites_json, version.sidebar_json, version.created_by
	FROM project_panels panel
	JOIN project_panel_versions version ON version.panel_id = panel.id AND version.version = panel.version`

func getPanel(ctx context.Context, queryer sqlx.QueryerContext, id string) (Panel, error) {
	return load[Panel](ctx, queryer, ErrPanelNotFound, selectPanels+" WHERE panel.id = ?", id)
}

func findPanel(ctx context.Context, queryer sqlx.QueryerContext, projectID, name string) (Panel, error) {
	return load[Panel](ctx, queryer, ErrPanelNotFound, selectPanels+" WHERE panel.project_id = ? AND panel.name = ?", projectID, name)
}

// ListPanels returns a project's panels in the order that users arranged.
func (s *Store) ListPanels(ctx context.Context, projectID string) ([]Panel, error) {
	if _, err := s.Get(ctx, projectID); err != nil {
		return nil, err
	}
	found := []Panel{}
	err := s.db.Reader.SelectContext(ctx, &found, selectPanels+" WHERE panel.project_id = ? ORDER BY panel.position", projectID)
	return found, errors.Wrap(err, "failed to list panels")
}

// GetPanel returns a panel by its ID.
func (s *Store) GetPanel(ctx context.Context, id string) (Panel, error) {
	return getPanel(ctx, s.db.Reader, id)
}

// FindPanel returns a project's panel by its name.
func (s *Store) FindPanel(ctx context.Context, projectID, name string) (Panel, error) {
	return findPanel(ctx, s.db.Reader, projectID, name)
}

// PanelVersions lists the versions that are kept, newest first.
func (s *Store) PanelVersions(ctx context.Context, id string) ([]PanelVersion, error) {
	versions := []PanelVersion{}
	err := s.db.Reader.SelectContext(ctx, &versions, `SELECT version, sites_json, sidebar_json, note, created_by, created_at
		FROM project_panel_versions WHERE panel_id = ? ORDER BY version DESC`, id)
	return versions, errors.Wrap(err, "failed to list panel versions")
}

// PanelHTML returns the compressed document of one version.
func (s *Store) PanelHTML(ctx context.Context, id string, version int64) ([]byte, error) {
	return load[[]byte](
		ctx, s.db.Reader, Invalidf("the panel has no version %d; it may be older than the %d that are kept", version, maxPanelVersions),
		"SELECT html_gzip FROM project_panel_versions WHERE panel_id = ? AND version = ?", id, version,
	)
}

func normalizePanelText(title, icon *string) error {
	if title != nil {
		if *title = strings.TrimSpace(*title); *title == "" || utf8.RuneCountInString(*title) > maxPanelTitle {
			return Invalidf("a panel needs a title of at most %d characters", maxPanelTitle)
		}
	}
	if icon != nil && *icon != "" && !slices.Contains(panels.Icons, *icon) {
		return Invalidf("%q is not a panel icon; use one of %s", *icon, strings.Join(panels.Icons, ", "))
	}
	return nil
}

// SavePanel publishes a panel's next version, or creates the panel when the
// change has no version. What a change leaves out stays as it is.
func (s *Store) SavePanel(ctx context.Context, projectID, actor string, change PanelApplyRequest) (panel Panel, created []string, err error) {
	if err := validateName("panel", change.Name); err != nil {
		return Panel{}, nil, err
	}
	if err := normalizePanelText(change.Title, change.Icon); err != nil {
		return Panel{}, nil, err
	}
	if err := change.Sidebar.Validate(); err != nil {
		return Panel{}, nil, Invalidf("%v", err)
	}
	if utf8.RuneCountInString(change.Note) > maxPanelNote {
		return Panel{}, nil, Invalidf("a note can have at most %d characters", maxPanelNote)
	}
	if _, err := panels.Decompress(change.HTML); err != nil {
		return Panel{}, nil, Invalidf("%v", err)
	}
	if change.Sites != nil {
		sites, err := panels.NormalizeSites(change.Sites)
		if err != nil {
			return Panel{}, nil, Invalidf("%v", err)
		}
		change.Sites = sites
	}
	panel, err = s.changePanel(ctx, func(tx *sqlx.Tx, now time.Time) (string, error) {
		current, err := findPanel(ctx, tx, projectID, change.Name)
		exists := err == nil
		switch {
		case err != nil && !errors.Is(err, ErrPanelNotFound):
			return "", err
		case exists && change.Version == 0:
			return "", panelConflict("the panel "+change.Name+" already exists; give its version to change it", current)
		case exists && change.Version != current.Version:
			return "", panelConflict("the panel "+change.Name+" changed since you read it", current)
		case !exists && change.Version != 0:
			return "", Invalidf("there is no panel %q; leave out the version to create it", change.Name)
		case !exists && change.Title == nil:
			return "", Invalidf("a new panel needs a title")
		}
		if !exists {
			if current, err = createPanel(ctx, tx, projectID, change, now); err != nil {
				return "", err
			}
		}
		if change.Title != nil {
			current.Title = *change.Title
		}
		if change.Icon != nil {
			current.Icon = *change.Icon
		}
		if change.Sites != nil {
			current.Sites = change.Sites
		}
		if change.Sidebar != nil || change.ClearSidebar {
			current.Sidebar = change.Sidebar
		}
		if created, err = defineMissing(ctx, tx, projectID, actor, change.Collections); err != nil {
			return "", err
		}
		return current.ID, publishPanel(ctx, tx, current, actor, change.Note, change.HTML, now)
	})
	return panel, created, err
}

func panelConflict(reason string, current Panel) error {
	return &ConflictError{Conflicts: []Conflict{{Reason: reason, Panel: &current}}}
}

func createPanel(ctx context.Context, tx *sqlx.Tx, projectID string, change PanelApplyRequest, now time.Time) (Panel, error) {
	if _, err := get(ctx, tx, projectID); err != nil {
		return Panel{}, err
	}
	var count, position int
	err := tx.QueryRowxContext(ctx, "SELECT COUNT(*), COALESCE(MAX(position) + 1, 0) FROM project_panels WHERE project_id = ?", projectID).Scan(&count, &position)
	if err != nil {
		return Panel{}, errors.Wrap(err, "failed to count the project's panels")
	}
	if count >= maxPanels {
		return Panel{}, Invalidf("a project can have at most %d panels", maxPanels)
	}
	panel := Panel{ID: convtypes.GenerateID(), ProjectID: projectID, Name: change.Name}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_panels (id, project_id, name, title, position, version, created_at, updated_at)
		VALUES (?, ?, ?, '', ?, 0, ?, ?)`, panel.ID, projectID, panel.Name, position, now, now)
	return panel, errors.Wrap(err, "failed to create the panel")
}

// publishPanel saves the next version and removes the oldest ones that no
// longer fit, but never a panel's current one.
func publishPanel(ctx context.Context, tx *sqlx.Tx, panel Panel, actor, note string, html []byte, now time.Time) error {
	version := panel.Version + 1
	_, err := tx.ExecContext(ctx, `INSERT INTO project_panel_versions
		(panel_id, version, html_gzip, sites_json, sidebar_json, note, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, panel.ID, version, html, panel.Sites, panel.Sidebar, note, actor, now)
	if err != nil {
		return errors.Wrap(err, "failed to save the panel's version")
	}
	_, err = tx.ExecContext(ctx, "UPDATE project_panels SET version = ?, title = ?, icon = ?, updated_at = ? WHERE id = ?",
		version, panel.Title, panel.Icon, now, panel.ID)
	if err != nil {
		return errors.Wrap(err, "failed to update the panel")
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM project_panel_versions WHERE panel_id = ? AND version <= ?", panel.ID, version-maxPanelVersions)
	if err != nil {
		return errors.Wrap(err, "failed to remove old panel versions")
	}
	_, err = tx.ExecContext(ctx, `WITH kept AS (
			SELECT version.rowid AS id, version.version = panel.version AS current,
				SUM(LENGTH(version.html_gzip)) OVER (
					ORDER BY version.version = panel.version DESC, version.created_at DESC, version.rowid DESC
				) AS total
			FROM project_panel_versions version JOIN project_panels panel ON panel.id = version.panel_id
			WHERE panel.project_id = ?
		)
		DELETE FROM project_panel_versions WHERE rowid IN (SELECT id FROM kept WHERE total > ? AND NOT current)`, panel.ProjectID, maxPanelBytes)
	return errors.Wrap(err, "failed to remove old panel versions")
}

// changePanel runs one change to a panel and returns the panel as saved.
func (s *Store) changePanel(ctx context.Context, apply func(*sqlx.Tx, time.Time) (string, error)) (Panel, error) {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return Panel{}, errors.Wrap(err, "failed to begin changing the panel")
	}
	defer tx.Rollback()
	id, err := apply(tx, time.Now().UTC())
	if err != nil {
		return Panel{}, err
	}
	panel, err := getPanel(ctx, tx, id)
	if err != nil {
		return Panel{}, err
	}
	return panel, errors.Wrap(tx.Commit(), "failed to save the panel")
}

// RestorePanel publishes an earlier version again. The project's data is not
// touched.
func (s *Store) RestorePanel(ctx context.Context, id, actor string, version int64) (Panel, error) {
	return s.changePanel(ctx, func(tx *sqlx.Tx, now time.Time) (string, error) {
		panel, err := getPanel(ctx, tx, id)
		if err != nil {
			return "", err
		}
		type document struct {
			HTML    []byte          `db:"html_gzip"`
			Sites   siteList        `db:"sites_json"`
			Sidebar *panels.Sidebar `db:"sidebar_json"`
		}
		earlier, err := load[document](ctx, tx, Invalidf("version %d is no longer kept", version),
			"SELECT html_gzip, sites_json, sidebar_json FROM project_panel_versions WHERE panel_id = ? AND version = ?", id, version)
		if err != nil {
			return "", err
		}
		panel.Sites = earlier.Sites
		panel.Sidebar = earlier.Sidebar
		return id, publishPanel(ctx, tx, panel, actor, fmt.Sprintf("Restored version %d", version), earlier.HTML, now)
	})
}

// UpdatePanel changes how a panel is shown.
func (s *Store) UpdatePanel(ctx context.Context, id string, settings PanelSettings) (Panel, error) {
	if err := normalizePanelText(settings.Title, settings.Icon); err != nil {
		return Panel{}, err
	}
	return s.changePanel(ctx, func(tx *sqlx.Tx, _ time.Time) (string, error) {
		panel, err := getPanel(ctx, tx, id)
		if err != nil {
			return "", err
		}
		_, err = tx.ExecContext(ctx, "UPDATE project_panels SET title = COALESCE(?, title), icon = COALESCE(?, icon) WHERE id = ?",
			settings.Title, settings.Icon, id)
		if err != nil || settings.Position == nil {
			return id, errors.Wrap(err, "failed to update the panel")
		}
		var order []string
		err = tx.SelectContext(ctx, &order, "SELECT id FROM project_panels WHERE project_id = ? AND id <> ? ORDER BY position", panel.ProjectID, id)
		if err != nil {
			return "", errors.Wrap(err, "failed to list the project's panels")
		}
		order = slices.Insert(order, min(max(*settings.Position, 0), len(order)), id)
		for position, panelID := range order {
			if _, err := tx.ExecContext(ctx, "UPDATE project_panels SET position = ? WHERE id = ?", position, panelID); err != nil {
				return "", errors.Wrap(err, "failed to order the project's panels")
			}
		}
		return id, nil
	})
}

// ApproveSites replaces the sites that a panel may reach. Only a user can do
// this: no agent tool calls it.
func (s *Store) ApproveSites(ctx context.Context, id string, sites []string) (Panel, error) {
	sites, err := panels.NormalizeSites(sites)
	if err != nil {
		return Panel{}, Invalidf("%v", err)
	}
	return s.changePanel(ctx, func(tx *sqlx.Tx, _ time.Time) (string, error) {
		_, err := tx.ExecContext(ctx, "UPDATE project_panels SET approved_sites_json = ? WHERE id = ?", siteList(sites), id)
		return id, errors.Wrap(err, "failed to approve the panel's sites")
	})
}

// DeletePanel deletes a panel with its versions, and returns the ID of its
// project, whose data stays.
func (s *Store) DeletePanel(ctx context.Context, id string) (projectID string, err error) {
	return load[string](ctx, s.db.Writer, ErrPanelNotFound, "DELETE FROM project_panels WHERE id = ? RETURNING project_id", id)
}

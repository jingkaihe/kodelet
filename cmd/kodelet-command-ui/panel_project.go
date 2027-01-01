package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/migrations"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/pkg/errors"
)

// Use the real project store, not a second interpretation of the template's
// schema, collection defaults, sidebar filters or row limits.
type panelProject struct {
	database *db.DB
	store    *projects.Store
	id       string
}

func newPanelProject(ctx context.Context, workspace string, template *panels.Template, fixture string, report *panelReport) (*panelProject, error) {
	// A bare HTML preview has no definitions to validate or items to seed.
	if template == nil && fixture == "" {
		return &panelProject{}, nil
	}
	database, err := db.Open(ctx, filepath.Join(workspace, "storage.db"))
	if err != nil {
		return nil, err
	}
	p := &panelProject{database: database, store: projects.NewStore(database)}
	if err := p.prepare(ctx, template, fixture, report); err != nil {
		p.close()
		return nil, err
	}
	return p, nil
}

func (p *panelProject) close() {
	if p.database != nil {
		_ = p.database.Close()
	}
}

func (p *panelProject) prepare(ctx context.Context, template *panels.Template, fixture string, report *panelReport) error {
	if err := db.NewMigrationRunner(p.database).Run(ctx, migrations.All()); err != nil {
		return err
	}
	project, err := p.store.Create(ctx, projects.CreateRequest{Settings: projects.Settings{Name: "Preview"}})
	if err != nil {
		return err
	}
	p.id = project.ID
	if template != nil {
		request := projects.PanelApplyRequest{Name: template.Name}
		if err := tools.FillFromTemplate(&request, []panels.Template{*template}, template.ID); err != nil {
			return err
		}
		_, report.Collections, err = p.store.SavePanel(ctx, p.id, "user", request)
		if err != nil {
			return errors.Wrap(err, "could not add the template to a new project")
		}
	}
	if fixture != "" {
		if err := p.seed(ctx, fixture, report.Collections); err != nil {
			return errors.Wrap(err, "invalid fixture")
		}
	}
	report.Sidebar, err = p.sidebar(ctx)
	return err
}

func (p *panelProject) seed(ctx context.Context, path string, created []string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var collections map[string][]projects.ItemChange
	if err := json.Unmarshal(data, &collections); err != nil {
		return err
	}
	if collections == nil {
		return errors.New("expected an object mapping collection names to arrays of items")
	}
	for name, items := range collections {
		// A panel can also read a collection supplied by the project itself.
		if !slices.Contains(created, name) {
			_, err := p.store.Apply(ctx, p.id, "user", projects.ApplyRequest{
				Collection: name,
				Definition: &projects.DefinitionChange{Description: "Provided by the fixture"},
			})
			if err != nil {
				return err
			}
		}
		for batch := range slices.Chunk(items, 200) {
			_, err := p.store.Apply(ctx, p.id, "user", projects.ApplyRequest{Collection: name, Items: batch})
			if err != nil {
				return errors.Wrapf(err, "collection %q", name)
			}
		}
	}
	return nil
}

func (p *panelProject) load(ctx context.Context, name string) (json.RawMessage, error) {
	if p.store == nil {
		return json.RawMessage("[]"), nil
	}
	page, err := p.store.GetItems(ctx, p.id, projects.GetRequest{Collection: name}, 0)
	if err != nil {
		return nil, err
	}
	return json.Marshal(page.Items)
}

func (p *panelProject) sidebar(ctx context.Context) ([]projects.SidebarSection, error) {
	return p.store.Sidebar(ctx, p.id)
}

// The browser simulates changes in memory for both kinds of check. Replay the
// requests only in this disposable project, with its own item versions.
func (p *panelProject) replay(ctx context.Context, changes []json.RawMessage) error {
	for _, raw := range changes {
		var change struct {
			Change, Collection, ID string
			Data                   map[string]any
		}
		if err := json.Unmarshal(raw, &change); err != nil {
			return err
		}
		if change.Change == "openLink" {
			continue
		}
		item := projects.ItemChange{ID: change.ID, Data: change.Data}
		if change.Change != "create" {
			page, err := p.store.GetItems(ctx, p.id, projects.GetRequest{
				Collection: change.Collection, IDs: []string{change.ID},
			}, 0)
			if err != nil {
				return err
			}
			if len(page.Items) == 0 {
				return errors.Errorf("no item %q in %s", change.ID, change.Collection)
			}
			item.Version = page.Items[0].Version
		}
		if change.Change == "delete" {
			_, err := p.store.DeleteItems(ctx, p.id, "user", projects.DeleteRequest{
				Collection: change.Collection, Items: []projects.ItemVersion{{ID: item.ID, Version: item.Version}},
			})
			if err != nil {
				return err
			}
		} else {
			_, err := p.store.Apply(ctx, p.id, "user", projects.ApplyRequest{
				Collection: change.Collection, Items: []projects.ItemChange{item},
			})
			if err != nil {
				return errors.Wrapf(err, "%s in %q", change.Change, change.Collection)
			}
		}
	}
	return nil
}

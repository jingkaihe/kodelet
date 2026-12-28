package projects_test

import (
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSidebarLiveItems(t *testing.T) {
	f := newDataFixture(t)
	ctx := t.Context()
	html, err := panels.Compress([]byte("<p>Board</p>"))
	require.NoError(t, err)
	save := func(name string, sidebar *panels.Sidebar) projects.Panel {
		t.Helper()
		panel, _, err := f.store.SavePanel(ctx, f.project, agent, projects.PanelApplyRequest{
			Name: name, Title: &name, HTML: html, Sidebar: sidebar,
		})
		require.NoError(t, err)
		return panel
	}
	save("plain", nil)
	missing := save("notes", &panels.Sidebar{Title: "Notes", Collection: "notes", Label: "text"})
	board := save("board", &panels.Sidebar{
		Title: "Open", Collection: "tasks", Label: "task.name",
		Where: object{"done": false, "owner": nil, "priority": 2},
	})
	_, err = f.store.UpdatePanel(ctx, board.ID, projects.PanelSettings{Position: new(0)})
	require.NoError(t, err)
	check := func(rows []projects.SidebarRow) {
		t.Helper()
		sections, err := f.store.Sidebar(ctx, f.project)
		require.NoError(t, err)
		assert.Equal(t, []projects.SidebarSection{
			{PanelID: board.ID, PanelName: board.Name, Title: "Open", Collection: "tasks", Rows: rows},
			{PanelID: missing.ID, PanelName: missing.Name, Title: "Notes", Collection: "notes", Rows: []projects.SidebarRow{}},
		}, sections)
	}
	check([]projects.SidebarRow{})
	item := func(id string, label any) projects.ItemChange {
		return change(id, 0, object{"done": false, "priority": 2, "task.name": label})
	}
	version := f.save(agent,
		change("assigned", 0, object{"done": false, "priority": 2, "owner": "Pat"}),
		change("other", 0, object{"done": false, "priority": "2"}),
		item("z", "  Pay\n  bill  "), item("y", strings.Repeat("界", 81)),
		item("missing", nil), item("empty", " "), item("object", object{"private": "hidden"}),
		item("list", []any{1}), item("number", 42), item("bool", false), item("a", "Last"),
	)
	want := []projects.SidebarRow{
		{ID: "z", Label: "Pay bill"},
		{ID: "y", Label: strings.Repeat("界", 79) + "…"},
		{ID: "missing", Label: "missing"},
		{ID: "empty", Label: "empty"},
		{ID: "object", Label: "object"},
		{ID: "list", Label: "list"},
		{ID: "number", Label: "42"},
		{ID: "bool", Label: "false"},
	}
	check(want)
	f.save(agent, change("z", version, object{"done": true}), change("y", version, object{"task.name": "Edited"}))
	f.delete(agent, "missing", version)
	updated := []projects.SidebarRow{{ID: "y", Label: "Edited"}}
	updated = append(updated, want[3:]...)
	updated = append(updated, projects.SidebarRow{ID: "a", Label: "Last"})
	check(updated)
	require.NoError(t, f.store.SetCollectionDeleted(ctx, f.project, "tasks", true))
	check([]projects.SidebarRow{})
	require.NoError(t, f.store.SetCollectionDeleted(ctx, f.project, "tasks", false))
	check(updated)
}

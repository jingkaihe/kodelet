package projects

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type panelFixture struct {
	*testing.T
	store   *Store
	project string
}

func newPanelFixture(t *testing.T) panelFixture {
	t.Helper()
	store := NewStore(dbtest.OpenTemp(t))
	project, err := store.Create(t.Context(), CreateRequest{Settings: Settings{Name: "Webshop"}})
	require.NoError(t, err)
	return panelFixture{T: t, store: store, project: project.ID}
}

func document(t *testing.T, html string) []byte {
	t.Helper()
	compressed, err := panels.Compress([]byte(html))
	require.NoError(t, err)
	return compressed
}

func (f panelFixture) try(change PanelApplyRequest) (Panel, error) {
	f.Helper()
	if change.HTML == nil {
		change.HTML = document(f.T, "<p>Board</p>")
	}
	panel, _, err := f.store.SavePanel(f.Context(), f.project, "conversation:chat", change)
	return panel, err
}

func (f panelFixture) save(change PanelApplyRequest) Panel {
	f.Helper()
	panel, err := f.try(change)
	require.NoError(f, err)
	return panel
}

func (f panelFixture) refused(change PanelApplyRequest, want string) error {
	f.Helper()
	_, err := f.try(change)
	require.ErrorContains(f, err, want)
	return err
}

func (f panelFixture) versions(id string) []int64 {
	f.Helper()
	versions, err := f.store.PanelVersions(f.Context(), id)
	require.NoError(f, err)
	numbers := make([]int64, len(versions))
	for i, version := range versions {
		numbers[i] = version.Version
	}
	return numbers
}

func TestPanelPublishAndRestore(t *testing.T) {
	f := newPanelFixture(t)
	f.refused(PanelApplyRequest{Name: "board"}, "needs a title")
	f.refused(PanelApplyRequest{Name: "Board", Title: new("Board")}, "is not a panel name")
	f.refused(PanelApplyRequest{Name: "board", Title: new(" ")}, "needs a title")
	f.refused(PanelApplyRequest{Name: "board", Title: new("Board"), Icon: new("skull")}, "is not a panel icon")
	f.refused(PanelApplyRequest{Name: "board", Title: new("Board"), Sites: []string{"*"}}, "is not a site")
	f.refused(PanelApplyRequest{Name: "board", Title: new("Board"), HTML: []byte("raw")}, "not compressed correctly")
	f.refused(PanelApplyRequest{Name: "board", Title: new("Board"), Version: 1}, "there is no panel")

	first := f.save(PanelApplyRequest{Name: "board", Title: new(" Board "), Icon: new("board"), Sites: []string{"unpkg.com"}, Note: "First"})
	assert.Equal(t, "Board", first.Title)
	assert.EqualValues(t, 1, first.Version)
	assert.Equal(t, []string{"unpkg.com"}, first.UnapprovedSites())
	assert.Empty(t, first.UsableSites())

	// What an update leaves out stays, and a stale one is refused.
	second := f.save(PanelApplyRequest{Name: "board", Version: 1, HTML: document(t, "<p>Dates</p>")})
	assert.Equal(t, []any{"Board", "board", siteList{"unpkg.com"}}, []any{second.Title, second.Icon, second.Sites})
	var conflict *ConflictError
	require.ErrorAs(t, f.refused(PanelApplyRequest{Name: "board", Version: 1}, "changed since you read it"), &conflict)
	assert.EqualValues(t, 2, conflict.Conflicts[0].Panel.Version)
	f.refused(PanelApplyRequest{Name: "board", Title: new("Board")}, "already exists")

	approved, err := f.store.ApproveSites(t.Context(), first.ID, []string{"unpkg.com"})
	require.NoError(t, err)
	assert.Empty(t, approved.UnapprovedSites())
	third := f.save(PanelApplyRequest{Name: "board", Version: 2, Sites: []string{"unpkg.com", "example.com"}})
	assert.Equal(t, []string{"example.com"}, third.UnapprovedSites(), "a new site needs a new approval")
	assert.Equal(t, []string{"unpkg.com"}, third.UsableSites())

	restored, err := f.store.RestorePanel(t.Context(), first.ID, "user:Anna", 1)
	require.NoError(t, err)
	assert.EqualValues(t, 4, restored.Version)
	assert.Equal(t, siteList{"unpkg.com"}, restored.Sites)
	html, err := f.store.PanelHTML(t.Context(), first.ID, 4)
	require.NoError(t, err)
	assert.Equal(t, document(t, "<p>Board</p>"), html)
	_, err = f.store.RestorePanel(t.Context(), first.ID, "user:Anna", 99)
	assert.ErrorContains(t, err, "no longer kept")
}

func TestPanelSidebarVersions(t *testing.T) {
	f := newPanelFixture(t)
	invalid := &panels.Sidebar{Title: "Tasks", Collection: "bad/name", Label: "title"}
	var refused *InvalidError
	require.ErrorAs(t, f.refused(PanelApplyRequest{
		Name: "board", Title: new("Board"), Sidebar: invalid,
	}, "sidebar collection"), &refused)

	open := &panels.Sidebar{
		Title: "Open", Collection: "tasks", Label: "title", Where: map[string]any{"done": false},
	}
	first := f.save(PanelApplyRequest{Name: "board", Title: new("Board"), Sidebar: open})
	assert.Equal(t, open, first.Sidebar)
	edited := f.save(PanelApplyRequest{Name: "board", Version: first.Version})
	assert.Equal(t, open, edited.Sidebar, "editing the HTML keeps the section")
	all := &panels.Sidebar{Title: "All tasks", Collection: "tasks", Label: "name"}
	replaced := f.save(PanelApplyRequest{Name: "board", Version: edited.Version, Sidebar: all})
	assert.Equal(t, all, replaced.Sidebar)
	cleared := f.save(PanelApplyRequest{Name: "board", Version: replaced.Version, ClearSidebar: true})
	assert.Nil(t, cleared.Sidebar)

	versions, err := f.store.PanelVersions(t.Context(), first.ID)
	require.NoError(t, err)
	require.Len(t, versions, 4)
	assert.Nil(t, versions[0].Sidebar)
	assert.Equal(t, all, versions[1].Sidebar)
	assert.Equal(t, open, versions[2].Sidebar)
	restored, err := f.store.RestorePanel(t.Context(), first.ID, "user", first.Version)
	require.NoError(t, err)
	assert.Equal(t, open, restored.Sidebar)
	restored, err = f.store.RestorePanel(t.Context(), first.ID, "user", cleared.Version)
	require.NoError(t, err)
	assert.Nil(t, restored.Sidebar)
}

func TestPanelOrderAndDeletion(t *testing.T) {
	f := newPanelFixture(t)
	names := func() string {
		list, err := f.store.ListPanels(t.Context(), f.project)
		require.NoError(t, err)
		found := make([]string, len(list))
		for i, panel := range list {
			found[i] = panel.Name
		}
		return strings.Join(found, " ")
	}
	created := map[string]Panel{}
	for _, name := range []string{"a", "b", "c"} {
		created[name] = f.save(PanelApplyRequest{Name: name, Title: new(name)})
	}
	for _, move := range []struct {
		name     string
		position int
		want     string
	}{{"c", 0, "c a b"}, {"c", 1, "a c b"}, {"a", 9, "c b a"}, {"b", -1, "b c a"}} {
		_, err := f.store.UpdatePanel(t.Context(), created[move.name].ID, PanelSettings{Position: &move.position})
		require.NoError(t, err)
		assert.Equal(t, move.want, names())
	}
	renamed, err := f.store.UpdatePanel(t.Context(), created["a"].ID, PanelSettings{Title: new("Alpha")})
	require.NoError(t, err)
	assert.Equal(t, "Alpha", renamed.Title)
	assert.EqualValues(t, 1, renamed.Version, "a rename is not a version")

	project, err := f.store.DeletePanel(t.Context(), created["c"].ID)
	require.NoError(t, err)
	assert.Equal(t, f.project, project)
	assert.Equal(t, "b a", names())
	assert.Empty(t, f.versions(created["c"].ID))
	_, err = f.store.DeletePanel(t.Context(), created["c"].ID)
	assert.ErrorIs(t, err, ErrPanelNotFound)
	for i := range maxPanels - 2 {
		f.save(PanelApplyRequest{Name: "more-" + strings.Repeat("x", i+1), Title: new("More")})
	}
	f.refused(PanelApplyRequest{Name: "last", Title: new("Last")}, "at most 20 panels")
}

func TestPanelVersionsAreLimitedButCurrentOnesSurvive(t *testing.T) {
	f := newPanelFixture(t)
	panel := f.save(PanelApplyRequest{Name: "many", Title: new("Many")})
	for version := range int64(24) {
		panel = f.save(PanelApplyRequest{Name: "many", Version: version + 1})
	}
	versions := f.versions(panel.ID)
	assert.Len(t, versions, 20)
	assert.EqualValues(t, 25, versions[0])

	// Over the project's limit the oldest go first, across panels.
	previous := maxPanelBytes
	maxPanelBytes = 64 << 10
	t.Cleanup(func() { maxPanelBytes = previous })
	random := rand.New(rand.NewPCG(1, 2))
	large := func() []byte {
		text := make([]byte, 26<<10)
		for i := range text {
			text[i] = byte('0' + random.IntN(64))
		}
		return document(t, string(text))
	}
	old := f.save(PanelApplyRequest{Name: "old", Title: new("Old"), HTML: large()})
	busy := f.save(PanelApplyRequest{Name: "busy", Title: new("Busy"), HTML: large()})
	for version := range int64(5) {
		busy = f.save(PanelApplyRequest{Name: "busy", Version: version + 1, HTML: large()})
	}
	assert.Equal(t, []int64{6, 5}, f.versions(busy.ID))
	assert.Equal(t, []int64{1}, f.versions(old.ID), "a panel never loses its current version")
	assert.EqualValues(t, []int64{25}, f.versions(panel.ID))
}

func TestPanelBringsTheCollectionsItNeeds(t *testing.T) {
	f := newPanelFixture(t)
	described := func() map[string]string {
		result, err := f.store.Describe(t.Context(), f.project, DescribeRequest{}, false)
		require.NoError(t, err)
		found := map[string]string{}
		for _, collection := range result.Collections {
			found[collection.Name] = collection.Description + string(collection.Schema)
		}
		return found
	}
	define := func(name, description string) {
		_, err := f.store.Apply(t.Context(), f.project, "user", ApplyRequest{Collection: name, Definition: &DefinitionChange{Description: description}})
		require.NoError(t, err)
	}
	define("notes", "Our notes.")
	define("old", "Deleted.")
	require.NoError(t, f.store.SetCollectionDeleted(t.Context(), f.project, "old", true))
	publish := func(name string, collections ...panels.Collection) ([]string, error) {
		_, created, err := f.store.SavePanel(t.Context(), f.project, "conversation:chat", PanelApplyRequest{
			Name: name, Title: new("Board"), HTML: document(t, "<p>Board</p>"), Collections: collections,
		})
		return created, err
	}
	tasks := panels.Collection{Name: "tasks", Description: "Work to do.", Schema: map[string]any{"type": "object"}}

	// A refusal saves neither the panel nor any collection.
	for want, bad := range map[string]panels.Collection{
		"a user deleted the collection": {Name: "old", Description: "Mine now."},
		"the schema cannot be used":     {Name: "bad", Description: "Bad.", Schema: map[string]any{"type": 5}},
		"is not a collection name":      {Name: "Bad!", Description: "Bad."},
	} {
		_, err := publish("board", tasks, bad)
		assert.ErrorContains(t, err, want)
		_, err = f.store.FindPanel(t.Context(), f.project, "board")
		require.ErrorIs(t, err, ErrPanelNotFound)
		assert.Equal(t, map[string]string{"notes": "Our notes."}, described())
	}

	created, err := publish("board", tasks, panels.Collection{Name: "notes", Description: "Other notes."})
	require.NoError(t, err)
	assert.Equal(t, []string{"tasks"}, created)
	assert.Equal(t, map[string]string{"notes": "Our notes.", "tasks": `Work to do.{"type":"object"}`}, described(), "what exists keeps its meaning")
	created, err = publish("second", tasks)
	require.NoError(t, err)
	assert.Empty(t, created)
}

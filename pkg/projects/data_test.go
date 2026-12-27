package projects_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	agent = "conversation:chat"
	anna  = "user:Anna"
)

type object = map[string]any

// dataFixture is a project with a tasks collection.
type dataFixture struct {
	*testing.T
	db      *db.DB
	store   *projects.Store
	project string
}

func newDataFixture(t *testing.T) dataFixture {
	t.Helper()
	database := dbtest.OpenTemp(t)
	store := projects.NewStore(database)
	f := dataFixture{T: t, db: database, store: store, project: createProject(t, store, projects.Settings{Name: "Webshop"}).ID}
	f.apply(agent, projects.ApplyRequest{Collection: "tasks", Definition: &projects.DefinitionChange{Description: "Work to do."}})
	return f
}

func (f dataFixture) apply(actor string, request projects.ApplyRequest) projects.ApplyResult {
	f.Helper()
	if request.Collection == "" {
		request.Collection = "tasks"
	}
	result, err := f.store.Apply(f.Context(), f.project, actor, request)
	require.NoError(f, err)
	return result
}

// save changes items in one request and returns the version they share.
func (f dataFixture) save(actor string, items ...projects.ItemChange) int64 {
	f.Helper()
	result := f.apply(actor, projects.ApplyRequest{Items: items})
	return result.Items[0].Version
}

func (f dataFixture) refused(items ...projects.ItemChange) error {
	f.Helper()
	before := f.items()
	_, err := f.store.Apply(f.Context(), f.project, agent, projects.ApplyRequest{Collection: "tasks", Items: items})
	require.Error(f, err)
	assert.Equal(f, before, f.items(), "a refused request must save nothing")
	return err
}

func (f dataFixture) get(request projects.GetRequest) projects.GetResult {
	f.Helper()
	request.Collection = "tasks"
	result, err := f.store.GetItems(f.Context(), f.project, request, 0)
	require.NoError(f, err)
	return result
}

// items maps each task to its data and version, such as {"title":"x"}@2.
func (f dataFixture) items() map[string]string {
	f.Helper()
	items := map[string]string{}
	for _, item := range f.get(projects.GetRequest{}).Items {
		items[item.ID] = fmt.Sprintf("%s@%d", item.Data, item.Version)
	}
	return items
}

func (f dataFixture) delete(actor, id string, version int64) {
	f.Helper()
	_, err := f.store.DeleteItems(f.Context(), f.project, actor, projects.DeleteRequest{
		Collection: "tasks",
		Items:      []projects.ItemVersion{{ID: id, Version: version}},
	})
	require.NoError(f, err)
}

// age moves everything saved so far into the past.
func (f dataFixture) age(by time.Duration) {
	f.Helper()
	then := time.Now().UTC().Add(-by)
	for _, statement := range []string{
		"UPDATE project_items SET created_at = CASE WHEN created_at = updated_at THEN ?1 ELSE created_at END, updated_at = ?1",
		"UPDATE project_item_history SET replaced_at = ?1",
		"UPDATE project_collections SET deleted_at = ?1 WHERE deleted_at IS NOT NULL",
	} {
		_, err := f.db.Writer.ExecContext(f.Context(), statement, then)
		require.NoError(f, err)
	}
}

func change(id string, version int64, data object) projects.ItemChange {
	return projects.ItemChange{ID: id, Version: version, Data: data}
}

func requireInvalid(t *testing.T, err error, want string) {
	t.Helper()
	var invalid *projects.InvalidError
	require.ErrorAs(t, err, &invalid)
	assert.ErrorContains(t, err, want)
}

func TestDataUpdatesMergeAndCheckVersions(t *testing.T) {
	f := newDataFixture(t)
	first := f.save(agent,
		change("pay", 0, object{"title": "Pay <now>", "tags": []any{"a", "b"}, "size": object{"w": 1, "h": 2}, "cost": json.Number("12345678901234567890")}),
		change("test", 0, object{"title": "Test"}))

	// Only the fields sent change, and numbers keep every digit.
	second := f.save(anna, change("pay", first, object{"tags": []any{"c"}, "size": object{"w": nil}, "status": "done"}))
	assert.Greater(t, second, first)
	assert.Equal(t, map[string]string{
		"pay":  fmt.Sprintf(`{"cost":12345678901234567890,"size":{"h":2},"status":"done","tags":["c"],"title":"Pay <now>"}@%d`, second),
		"test": fmt.Sprintf(`{"title":"Test"}@%d`, first),
	}, f.items())

	// Every conflict is reported with the current state, and nothing is saved.
	err := f.refused(change("test", first, object{"title": "New"}), change("pay", first, object{"title": "Old"}),
		change("test2", 7, object{}), change("pay2", 0, object{}))
	var conflict *projects.ConflictError
	require.ErrorAs(t, err, &conflict)
	require.Len(t, conflict.Conflicts, 2)
	assert.Equal(t, "item pay changed since you read it", conflict.Conflicts[0].Reason)
	assert.Equal(t, second, conflict.Conflicts[0].Item.Version)
	assert.Equal(t, "item test2 does not exist; it may have been deleted", conflict.Conflicts[1].Reason)
	require.ErrorAs(t, f.refused(change("pay", 0, object{"title": "Again"})), &conflict)
	assert.Equal(t, "item pay already exists", conflict.Conflicts[0].Reason)

	// Empty data, or a change that changes nothing, only checks the version.
	assert.Equal(t, first, f.save(agent, change("test", first, object{}), change("pay", second, object{"status": "done"})))
	require.ErrorAs(t, f.refused(change("test", first+1, object{}), change("new", 0, object{})), &conflict)

	generated := f.apply(agent, projects.ApplyRequest{Items: []projects.ItemChange{{Data: object{"title": "x"}}}})
	assert.NotEmpty(t, generated.Items[0].ID)
}

func TestDataRefusesInvalidRequests(t *testing.T) {
	f := newDataFixture(t)
	version := f.save(agent, change("pay", 0, object{"title": "Pay"}))
	requireInvalid(t, f.refused(change("a b", 0, object{})), "is not an item ID")
	requireInvalid(t, f.refused(change("x", 0, object{}), change("x", 0, object{})), "appears twice")
	requireInvalid(t, f.refused(projects.ItemChange{ID: "x"}), "either data or restore")
	requireInvalid(t, f.refused(projects.ItemChange{ID: "pay", Version: version, Data: object{}, Restore: 1}), "either data or restore")
	requireInvalid(t, f.refused(projects.ItemChange{ID: "pay", Version: version, Restore: 99}), "no earlier version 99")
	requireInvalid(t, f.refused(change("big", 0, object{"text": strings.Repeat("x", 64<<10)})), "at most 64 KiB")

	_, err := f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{Collection: "Tasks!", Items: []projects.ItemChange{{Data: object{}}}})
	requireInvalid(t, err, "is not a collection name")
	_, err = f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{Collection: "todos", Items: []projects.ItemChange{{Data: object{}}}})
	requireInvalid(t, err, `there is no collection "todos"; this project has tasks`)
	_, err = f.store.Apply(t.Context(), "missing", agent, projects.ApplyRequest{Collection: "tasks", Items: []projects.ItemChange{{Data: object{}}}})
	require.ErrorIs(t, err, projects.ErrNotFound)
}

func TestDataLimits(t *testing.T) {
	f := newDataFixture(t)
	batch := func(prefix string, size int, value object) projects.ApplyRequest {
		request := projects.ApplyRequest{Collection: "tasks"}
		for i := range size {
			request.Items = append(request.Items, change(fmt.Sprintf("%s-%d", prefix, i), 0, value))
		}
		return request
	}
	_, err := f.store.Apply(t.Context(), f.project, agent, batch("many", 201, object{}))
	requireInvalid(t, err, "at most 200 items")
	large := object{"text": strings.Repeat("x", 60<<10)}
	f.apply(agent, batch("large", 170, large))
	_, err = f.store.Apply(t.Context(), f.project, agent, batch("more", 10, large))
	requireInvalid(t, err, "at most 10 MiB")
	for i := range 4 {
		f.apply(agent, batch(fmt.Sprintf("small%d", i), 200, object{}))
	}
	_, err = f.store.Apply(t.Context(), f.project, agent, batch("last", 31, object{}))
	requireInvalid(t, err, `"tasks" can have at most 1000 items`)

	definition := &projects.DefinitionChange{Description: "Another."}
	for i := range 19 {
		f.apply(agent, projects.ApplyRequest{Collection: fmt.Sprintf("other-%d", i), Definition: definition})
	}
	_, err = f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{Collection: "one-more", Definition: definition})
	requireInvalid(t, err, "at most 20 collections")
}

func TestDataDefinitions(t *testing.T) {
	f := newDataFixture(t)
	f.save(agent, change("old", 0, object{"title": "Old", "status": "waiting"}))
	schema := object{
		"type":       "object",
		"required":   []any{"title"},
		"properties": object{"status": object{"enum": []any{"open", "done"}}},
	}
	describe := func() projects.Collection {
		result, err := f.store.Describe(t.Context(), f.project, projects.DescribeRequest{Collection: "tasks"}, false)
		require.NoError(t, err)
		assert.Equal(t, "Webshop", result.Project)
		return result.Collections[0]
	}

	// Creating a collection that exists is refused with what it means.
	define := func(definition projects.DefinitionChange, items ...projects.ItemChange) (projects.ApplyResult, error) {
		return f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{Collection: "tasks", Definition: &definition, Items: items})
	}
	_, err := define(projects.DefinitionChange{Description: "Mine."})
	var conflict *projects.ConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, "Work to do.", conflict.Conflicts[0].Definition.Description)

	// A new schema leaves existing items alone, says how many do not match, and
	// applies to items in the same request.
	_, err = define(projects.DefinitionChange{Version: describe().Version, Schema: schema}, change("new", 0, object{"status": "open"}))
	requireInvalid(t, err, `item "new" does not match the definition of tasks: at '': missing property 'title'`)
	result, err := define(projects.DefinitionChange{Version: describe().Version, Schema: schema}, change("new", 0, object{"title": "New", "status": "open"}))
	require.NoError(t, err)
	assert.Equal(t, 1, result.Definition.NotMatching)
	saved := describe()
	assert.Equal(t, "Work to do.", saved.Description)
	assert.Equal(t, result.Definition.Version, saved.Version)
	assert.Equal(t, 2, saved.Count)
	old := f.get(projects.GetRequest{IDs: []string{"old"}}).Items[0]
	requireInvalid(t, f.refused(change("old", old.Version, object{"title": "Older"})), "at '/status': value must be one of 'open', 'done'")
	f.save(agent, change("old", old.Version, object{"status": nil}))

	_, err = define(projects.DefinitionChange{Version: saved.Version, Schema: object{"$ref": "https://example.com/schema.json"}})
	requireInvalid(t, err, "the schema cannot be used")
	_, err = define(projects.DefinitionChange{Version: saved.Version, Schema: object{}})
	require.NoError(t, err)
	assert.Empty(t, describe().Schema)

	other, err := f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{Collection: "todos", Definition: &projects.DefinitionChange{Description: "Things."}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tasks"}, other.Collections, "a new collection names the others")
	_, err = f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{Collection: "notes", Definition: &projects.DefinitionChange{}})
	requireInvalid(t, err, "needs a description")
}

func TestDataGetItems(t *testing.T) {
	f := newDataFixture(t)
	for i := range 5 {
		f.save(agent, change(fmt.Sprintf("t%d", i), 0, object{"n": i, "status": map[bool]string{true: "open", false: "done"}[i%2 == 0]}))
	}
	ids := func(result projects.GetResult) string {
		found := make([]string, len(result.Items))
		for i, item := range result.Items {
			found[i] = item.ID
		}
		return strings.Join(found, " ")
	}
	assert.Equal(t, "t0 t2 t4", ids(f.get(projects.GetRequest{Where: object{"status": "open"}})))
	assert.Equal(t, "t2", ids(f.get(projects.GetRequest{Where: object{"status": "open", "n": 2.0}})))
	assert.Equal(t, "t0 t1 t2 t3 t4", ids(f.get(projects.GetRequest{Where: object{"owner": nil}})))

	// Pages continue in creation order, even after an item on an earlier page is gone.
	page := f.get(projects.GetRequest{Limit: 2})
	assert.Equal(t, "t0 t1", ids(page))
	f.delete(agent, "t1", page.Items[1].Version)
	page = f.get(projects.GetRequest{Limit: 2, Cursor: page.Next})
	assert.Equal(t, "t2 t3", ids(page))
	page = f.get(projects.GetRequest{Limit: 2, Cursor: page.Next})
	assert.Equal(t, "t4", ids(page))
	assert.Empty(t, page.Next)

	result := f.get(projects.GetRequest{IDs: []string{"t3", "t1", "t0"}})
	assert.Equal(t, "t3 t0", ids(result))
	assert.Equal(t, []string{"t1"}, result.Missing)
	deleted := f.get(projects.GetRequest{IDs: []string{"t1"}, History: true}).Items[0]
	assert.Zero(t, deleted.Version)
	assert.JSONEq(t, `{"n":1,"status":"done"}`, string(deleted.History[0].Data))

	// An answer for a model ends early instead of filling its context.
	f.save(agent, change("large", 0, object{"text": strings.Repeat("x", 1000)}))
	small, err := f.store.GetItems(t.Context(), f.project, projects.GetRequest{Collection: "tasks"}, 200)
	require.NoError(t, err)
	assert.Equal(t, "t0 t2 t3 t4", ids(small))
	assert.NotEmpty(t, small.Next)
	_, err = f.store.GetItems(t.Context(), f.project, projects.GetRequest{Collection: "tasks", IDs: []string{"t0", "large"}}, 200)
	requireInvalid(t, err, "ask for fewer ids")
	_, err = f.store.GetItems(t.Context(), f.project, projects.GetRequest{Collection: "tasks", History: true}, 0)
	requireInvalid(t, err, "history needs ids")
}

func TestDataRestoreCopiesTheEarlierValue(t *testing.T) {
	f := newDataFixture(t)
	first := f.save(agent, change("pay", 0, object{"title": "Pay"}))
	second := f.save(agent, change("pay", first, object{"title": "Paid", "extra": true}))

	third := f.save(agent, projects.ItemChange{ID: "pay", Version: second, Restore: first})
	assert.Equal(t, map[string]string{"pay": fmt.Sprintf(`{"title":"Pay"}@%d`, third)}, f.items(), "newer fields must not remain")
	f.delete(agent, "pay", third)

	// A deleted item comes back without a version, at one never used before.
	fourth := f.save(agent, projects.ItemChange{ID: "pay", Restore: second})
	assert.Greater(t, fourth, third+1)
	assert.Equal(t, map[string]string{"pay": fmt.Sprintf(`{"extra":true,"title":"Paid"}@%d`, fourth)}, f.items())
	history := f.get(projects.GetRequest{IDs: []string{"pay"}, History: true}).Items[0].History
	require.Len(t, history, 3)
	assert.Equal(t, []int64{third, second, first}, []int64{history[0].Version, history[1].Version, history[2].Version})
}

func TestDataUndoRequest(t *testing.T) {
	f := newDataFixture(t)
	first := f.save(anna, change("kept", 0, object{"title": "Kept"}), change("moved", 0, object{"title": "Moved"}))
	request := f.apply(agent, projects.ApplyRequest{Items: []projects.ItemChange{
		change("kept", first, object{"title": "Broken", "junk": 1}),
		change("moved", first, object{"title": "Also broken"}),
		change("added", 0, object{"name": "Added"}),
	}})
	revision := request.Items[0].Version
	since := f.save(anna, change("moved", revision, object{"title": "Fixed by hand"}))

	changes, err := f.store.Changes(t.Context(), f.project)
	require.NoError(t, err)
	require.Len(t, changes, 2, "a creation is listed only while nothing has replaced it")
	assert.Equal(t, anna, changes[0].By)
	assert.Equal(t, agent, changes[1].By)
	assert.Equal(t, []projects.ChangedItem{
		{Collection: "tasks", ID: "added", Action: "created", Title: "Added"},
		{Collection: "tasks", ID: "kept", Action: "updated", Title: "Kept"},
		{Collection: "tasks", ID: "moved", Action: "updated", Title: "Moved"},
	}, changes[1].Items)

	result, err := f.store.Undo(t.Context(), f.project, anna, revision)
	require.NoError(t, err)
	assert.Equal(t, "kept", result.Restored[0].ID)
	assert.Equal(t, "added", result.Deleted[0].ID)
	assert.Equal(t, "moved", result.Skipped[0].ID)
	undo := since + 1
	assert.Equal(t, map[string]string{
		"kept":  fmt.Sprintf(`{"title":"Kept"}@%d`, undo),
		"moved": fmt.Sprintf(`{"title":"Fixed by hand"}@%d`, since),
	}, f.items())

	// Undo is a change like any other, so it can be undone.
	_, err = f.store.Undo(t.Context(), f.project, anna, undo)
	require.NoError(t, err)
	assert.Contains(t, f.items()["kept"], `{"junk":1,"title":"Broken"}@`)
	assert.Contains(t, f.items()["added"], `{"name":"Added"}@`)

	// A deletion can be undone until the item is back.
	version := f.get(projects.GetRequest{IDs: []string{"moved"}}).Items[0].Version
	f.delete(agent, "moved", version)
	changes, err = f.store.Changes(t.Context(), f.project)
	require.NoError(t, err)
	assert.Equal(t, "deleted", changes[0].Items[0].Action)
	for range 2 {
		result, err = f.store.Undo(t.Context(), f.project, anna, changes[0].Revision)
		require.NoError(t, err)
	}
	assert.Equal(t, "moved", result.Skipped[0].ID)
	assert.Contains(t, f.items()["moved"], `{"title":"Fixed by hand"}@`)
	_, err = f.store.Undo(t.Context(), f.project, anna, 999)
	requireInvalid(t, err, "can no longer be undone")
}

func TestDataRapidEditsKeepTheValueFromBefore(t *testing.T) {
	f := newDataFixture(t)
	drag := func(actor string, version int64) int64 {
		for x := range 60 {
			version = f.save(actor, change("card", version, object{"x": x}))
		}
		return version
	}
	history := func() []projects.EarlierValue {
		return f.get(projects.GetRequest{IDs: []string{"card"}, History: true}).Items[0].History
	}
	version := f.save(agent, change("card", 0, object{"x": -1}))
	version = drag(anna, version)
	require.Len(t, history(), 1)
	assert.JSONEq(t, `{"x":-1}`, string(history()[0].Data))
	_, err := f.store.Undo(t.Context(), f.project, anna, version)
	require.NoError(t, err)
	assert.Contains(t, f.items()["card"], `{"x":-1}@`)

	// After a pause it is a new edit, and deleting keeps the latest value.
	f.age(2 * time.Minute)
	version = f.save(anna, change("card", version+1, object{"x": 100}))
	require.Len(t, history(), 3)
	f.delete(anna, "card", version)
	assert.JSONEq(t, `{"x":100}`, string(history()[0].Data))

	// Each agent request is kept, up to 50 values.
	drag(agent, 0)
	assert.Len(t, history(), 50)
}

func TestDataDeletedCollectionAndExpiry(t *testing.T) {
	f := newDataFixture(t)
	version := f.save(agent, change("pay", 0, object{"title": "Pay"}))
	f.save(agent, change("pay", version, object{"title": "Paid"}))
	hide := func(deleted bool) error {
		return f.store.SetCollectionDeleted(t.Context(), f.project, "tasks", deleted)
	}
	require.NoError(t, hide(true))
	requireInvalid(t, hide(true), "no such collection")
	_, err := f.store.GetItems(t.Context(), f.project, projects.GetRequest{Collection: "tasks"}, 0)
	requireInvalid(t, err, "a user deleted the collection")
	_, err = f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{Collection: "tasks", Definition: &projects.DefinitionChange{Description: "Mine now."}})
	requireInvalid(t, err, "its name cannot be reused")
	changes, err := f.store.Changes(t.Context(), f.project)
	require.NoError(t, err)
	assert.Empty(t, changes)
	for withDeleted, want := range map[bool]int{false: 0, true: 1} {
		description, err := f.store.Describe(t.Context(), f.project, projects.DescribeRequest{}, withDeleted)
		require.NoError(t, err)
		assert.Len(t, description.Collections, want)
	}

	require.NoError(t, hide(false))
	assert.Contains(t, f.items()["pay"], "Paid")
	f.age(31 * 24 * time.Hour)
	f.save(agent, change("new", 0, object{}))
	history := f.get(projects.GetRequest{IDs: []string{"pay"}, History: true}).Items[0]
	assert.Empty(t, history.History)
	changes, err = f.store.Changes(t.Context(), f.project)
	require.NoError(t, err)
	require.Len(t, changes, 1, "an expired change must not look like a creation that undo would delete")
	assert.Equal(t, "new", changes[0].Items[0].ID)

	require.NoError(t, hide(true))
	f.age(31 * 24 * time.Hour)
	requireInvalid(t, hide(false), "no such collection")
	f.apply(agent, projects.ApplyRequest{Collection: "tasks", Definition: &projects.DefinitionChange{Description: "Mine now."}})
	assert.Empty(t, f.items())
}

func TestDataUndoNeverMistakesAnUpdateForACreation(t *testing.T) {
	f := newDataFixture(t)
	version := f.save(anna, change("pay", 0, object{"title": "Pay"}))
	f.save(anna, change("pay", version, object{"title": "Paid"}))
	// A long edit's earlier value expires while the item itself is recent.
	_, err := f.db.Writer.ExecContext(t.Context(), "UPDATE project_item_history SET replaced_at = ?", time.Now().UTC().Add(-31*24*time.Hour))
	require.NoError(t, err)
	f.save(agent, change("other", 0, object{}))
	_, err = f.store.Undo(t.Context(), f.project, anna, version+1)
	requireInvalid(t, err, "can no longer be undone")
	assert.Contains(t, f.items()["pay"], "Paid")
}

func TestDataConcurrentUpdatesHaveOneWinner(t *testing.T) {
	f := newDataFixture(t)
	version := f.save(agent, change("pay", 0, object{"title": "Pay"}))
	errs := make([]error, 8)
	var group sync.WaitGroup
	for i := range errs {
		group.Go(func() {
			_, errs[i] = f.store.Apply(t.Context(), f.project, agent, projects.ApplyRequest{
				Collection: "tasks",
				Items:      []projects.ItemChange{change("pay", version, object{"by": i})},
			})
		})
	}
	group.Wait()
	saved := 0
	for _, err := range errs {
		var conflict *projects.ConflictError
		if err == nil {
			saved++
		} else {
			assert.ErrorAs(t, err, &conflict)
		}
	}
	assert.Equal(t, 1, saved)
	assert.Contains(t, f.items()["pay"], fmt.Sprintf("@%d", version+1), "a refused request must not use a revision")
}

func TestDataIsDeletedWithItsProject(t *testing.T) {
	f := newDataFixture(t)
	version := f.save(agent, change("pay", 0, object{}))
	f.save(agent, change("pay", version, object{"title": "Pay"}))
	require.NoError(t, f.store.Delete(t.Context(), f.project))
	for _, table := range []string{"project_collections", "project_items", "project_item_history"} {
		var count int
		require.NoError(t, f.db.Reader.GetContext(t.Context(), &count, "SELECT COUNT(*) FROM "+table))
		assert.Zero(t, count, table)
	}
}

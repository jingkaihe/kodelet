package projects

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"
)

const selectCollections = `SELECT name, version, description, CAST(schema_json AS BLOB) AS schema_json, deleted_at, (
		SELECT COUNT(*) FROM project_items item
		WHERE item.project_id = project_collections.project_id AND item.collection = project_collections.name
	) AS count
	FROM project_collections WHERE project_id = ?`

const selectItems = `SELECT rowid, id, version, CAST(data AS BLOB) AS data, updated_by, created_at, updated_at
	FROM project_items WHERE project_id = ? AND collection = ?`

// selectChanges lists what each request changed. An item's creation is known
// only while the item is unchanged, which is also when undoing it is safe.
const selectChanges = `WITH changed AS (
	SELECT past.replaced_by AS revision, past.replaced_at AS at, past.replaced_by_actor AS actor,
		past.collection, past.id, past.version, past.data,
		CASE WHEN EXISTS (
			SELECT 1 FROM project_items item WHERE item.project_id = past.project_id
				AND item.collection = past.collection AND item.id = past.id AND item.version = past.replaced_by
		) OR EXISTS (
			SELECT 1 FROM project_item_history later WHERE later.project_id = past.project_id
				AND later.collection = past.collection AND later.id = past.id AND later.version = past.replaced_by
		) THEN 'updated' ELSE 'deleted' END AS action
	FROM project_item_history past WHERE past.project_id = :project
	UNION ALL
	SELECT version, updated_at, updated_by, collection, id, version, data, 'created'
	FROM project_items WHERE project_id = :project AND created_at = updated_at AND updated_at > :since
)
SELECT changed.*, CAST(COALESCE(json_extract(data, '$.title'), json_extract(data, '$.name'), id) AS TEXT) AS title
FROM changed
JOIN project_collections shown ON shown.project_id = :project AND shown.name = changed.collection AND shown.deleted_at IS NULL`

type changeRow struct {
	ChangedItem
	Revision int64     `db:"revision"`
	At       time.Time `db:"at"`
	Actor    string    `db:"actor"`
	Version  int64     `db:"version"`
	Data     []byte    `db:"data"`
}

// Describe returns a project's collections by name, including those a user
// deleted and can still bring back when withDeleted is set.
func (s *Store) Describe(ctx context.Context, projectID string, request DescribeRequest, withDeleted bool) (Description, error) {
	project, err := s.Get(ctx, projectID)
	if err != nil {
		return Description{}, err
	}
	result := Description{Project: project.Name, Collections: []Collection{}}
	if request.Collection != "" {
		collection, err := findCollection(ctx, s.db.Reader, projectID, request.Collection)
		if err != nil {
			return Description{}, err
		}
		result.Collections = append(result.Collections, collection)
		return result, nil
	}
	query := selectCollections
	if !withDeleted {
		query += " AND deleted_at IS NULL"
	}
	err = s.db.Reader.SelectContext(ctx, &result.Collections, query+" ORDER BY name", projectID)
	return result, errors.Wrap(err, "failed to list collections")
}

// GetItems returns items from one collection. A positive maxBytes ends the
// answer early, so that a tool call cannot fill a model's context.
func (s *Store) GetItems(ctx context.Context, projectID string, request GetRequest, maxBytes int) (GetResult, error) {
	if request.History && len(request.IDs) == 0 {
		return GetResult{}, Invalidf("history needs ids")
	}
	if len(request.IDs) > maxItemsPerAnswer || request.Limit > maxItemsPerAnswer || request.Limit < 0 {
		return GetResult{}, Invalidf("one answer has at most %d items", maxItemsPerAnswer)
	}
	if _, err := findCollection(ctx, s.db.Reader, projectID, request.Collection); err != nil {
		return GetResult{}, err
	}
	if len(request.IDs) > 0 {
		return s.getItemsByID(ctx, projectID, request, maxBytes)
	}
	after := int64(0)
	if request.Cursor != "" {
		var err error
		if after, err = strconv.ParseInt(request.Cursor, 10, 64); err != nil {
			return GetResult{}, Invalidf("the cursor is not one that an earlier answer returned")
		}
	}
	limit := request.Limit
	if limit == 0 {
		limit = maxCollectionItems
		if maxBytes > 0 {
			limit = defaultItemsPerAnswer
		}
	}
	rows, err := s.db.Reader.QueryxContext(ctx, selectItems+" AND rowid > ? ORDER BY rowid", projectID, request.Collection, after)
	if err != nil {
		return GetResult{}, errors.Wrap(err, "failed to read items")
	}
	defer rows.Close()
	result, size := GetResult{Items: []Item{}}, 0
	for rows.Next() {
		var item Item
		if err := rows.StructScan(&item); err != nil {
			return GetResult{}, errors.Wrap(err, "failed to read an item")
		}
		if matches, err := matchesFields(item.Data, request.Where); err != nil {
			return GetResult{}, err
		} else if !matches {
			continue
		}
		size += len(item.Data)
		if count := len(result.Items); count > 0 && (count == limit || maxBytes > 0 && size > maxBytes) {
			result.Next = strconv.FormatInt(result.Items[count-1].RowID, 10)
			break
		}
		result.Items = append(result.Items, item)
	}
	return result, errors.Wrap(rows.Err(), "failed to read items")
}

func (s *Store) getItemsByID(ctx context.Context, projectID string, request GetRequest, maxBytes int) (GetResult, error) {
	result, size := GetResult{Items: []Item{}}, 0
	for _, id := range request.IDs {
		found, err := findItem(ctx, s.db.Reader, projectID, request.Collection, id)
		if err != nil {
			return GetResult{}, err
		}
		item := Item{ID: id}
		if found != nil {
			item = *found
			size += len(item.Data)
		}
		if request.History {
			history := []EarlierValue{}
			err := s.db.Reader.SelectContext(ctx, &history, `SELECT version, CAST(data AS BLOB) AS data, updated_by, replaced_at
				FROM project_item_history WHERE project_id = ? AND collection = ? AND id = ?
				ORDER BY version DESC`, projectID, request.Collection, id)
			if err != nil {
				return GetResult{}, errors.Wrap(err, "failed to read an item's history")
			}
			for i, value := range history {
				if size += len(value.Data); maxBytes > 0 && size > maxBytes && i > 0 {
					item.HistoryOmitted, history = len(history)-i, history[:i]
					break
				}
			}
			item.History = history
		}
		if found == nil && len(item.History) == 0 {
			result.Missing = append(result.Missing, id)
			continue
		}
		result.Items = append(result.Items, item)
	}
	if maxBytes > 0 && size > maxBytes && len(result.Items) > 1 {
		return GetResult{}, Invalidf("these items are larger than one answer's %d KiB; ask for fewer ids", maxBytes>>10)
	}
	return result, nil
}

func matchesFields(data []byte, where map[string]any) (bool, error) {
	if len(where) == 0 {
		return true, nil
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return false, errors.Wrap(err, "failed to read a stored item")
	}
	for field, want := range where {
		if !reflect.DeepEqual(fields[field], want) {
			return false, nil
		}
	}
	return true, nil
}

// findCollection returns a collection that is not deleted. Its error names the
// ones that exist, so an agent does not create a duplicate.
func findCollection(ctx context.Context, queryer sqlx.QueryerContext, projectID, name string) (Collection, error) {
	var collection Collection
	err := sqlx.GetContext(ctx, queryer, &collection, selectCollections+" AND name = ?", projectID, name)
	if err == nil && collection.DeletedAt == nil {
		return collection, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Collection{}, errors.Wrap(err, "failed to load the collection")
	}
	if err == nil {
		return Collection{}, deletedCollectionError(collection)
	}
	others, err := collectionNames(ctx, queryer, projectID, name)
	if err != nil {
		return Collection{}, err
	}
	if len(others) == 0 {
		return Collection{}, Invalidf("there is no collection %q; this project has none yet", name)
	}
	return Collection{}, Invalidf("there is no collection %q; this project has %s", name, strings.Join(others, ", "))
}

func deletedCollectionError(collection Collection) error {
	return Invalidf("a user deleted the collection %q; until %s they can bring it back in the project's settings, and its name cannot be reused",
		collection.Name, collection.DeletedAt.Add(historyRetention).Format(time.DateOnly))
}

func collectionNames(ctx context.Context, queryer sqlx.QueryerContext, projectID, except string) ([]string, error) {
	var names []string
	err := sqlx.SelectContext(ctx, queryer, &names, `SELECT name FROM project_collections
		WHERE project_id = ? AND name <> ? AND deleted_at IS NULL ORDER BY name`, projectID, except)
	return names, errors.Wrap(err, "failed to list collections")
}

func findItem(ctx context.Context, queryer sqlx.QueryerContext, projectID, collection, id string) (*Item, error) {
	var item Item
	err := sqlx.GetContext(ctx, queryer, &item, selectItems+" AND id = ?", projectID, collection, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // A missing item is an ordinary answer.
	}
	return &item, errors.Wrap(err, "failed to load an item")
}

// dataChange is one request's transaction. Its revision becomes the version of
// everything it saves, so versions are never reused.
type dataChange struct {
	*sqlx.Tx
	projectID string
	actor     string
	revision  int64
	now       time.Time
	saved     bool
}

// changeData runs one request that changes project data. All of it is saved, or
// none. A request that saves nothing takes no revision.
func (s *Store) changeData(ctx context.Context, projectID, actor string, apply func(*dataChange) error) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin changing project data")
	}
	defer tx.Rollback()
	change := &dataChange{Tx: tx, projectID: projectID, actor: actor, now: time.Now().UTC()}
	expired := change.now.Add(-historyRetention)
	for _, statement := range []string{
		"DELETE FROM project_item_history WHERE replaced_at < ?",
		"DELETE FROM project_collections WHERE deleted_at < ?",
	} {
		if _, err := tx.ExecContext(ctx, statement, expired); err != nil {
			return errors.Wrap(err, "failed to remove expired project data")
		}
	}
	err = tx.GetContext(ctx, &change.revision, "UPDATE projects SET revision = revision + 1 WHERE id = ? RETURNING revision", projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return errors.Wrap(err, "failed to number the change")
	}
	if err := apply(change); err != nil || !change.saved {
		return err
	}
	if err := change.checkLimits(ctx); err != nil {
		return err
	}
	return errors.Wrap(tx.Commit(), "failed to save project data")
}

func (c *dataChange) checkLimits(ctx context.Context) error {
	var usage struct {
		Collections int    `db:"collections"`
		Bytes       int    `db:"bytes"`
		Full        string `db:"full"`
	}
	err := c.GetContext(ctx, &usage, `WITH used AS (
			SELECT shown.name, COUNT(item.id) AS items, COALESCE(SUM(LENGTH(CAST(item.data AS BLOB))), 0) AS bytes
			FROM project_collections shown
			LEFT JOIN project_items item ON item.project_id = shown.project_id AND item.collection = shown.name
			WHERE shown.project_id = ? AND shown.deleted_at IS NULL GROUP BY shown.name
		)
		SELECT COUNT(*) AS collections, COALESCE(SUM(bytes), 0) AS bytes,
			COALESCE(MAX(CASE WHEN items > ? THEN name END), '') AS full FROM used`, c.projectID, maxCollectionItems)
	switch {
	case err != nil:
		return errors.Wrap(err, "failed to measure project data")
	case usage.Collections > maxCollections:
		return Invalidf("a project can have at most %d collections", maxCollections)
	case usage.Full != "":
		return Invalidf("the collection %q can have at most %d items", usage.Full, maxCollectionItems)
	case usage.Bytes > maxDataBytes:
		return Invalidf("a project can hold at most %d MiB of data", maxDataBytes>>20)
	}
	return nil
}

// keep moves an item's current value into its history. When a user changes an
// item again right away, the value from before they began stays instead, so
// dragging a card cannot push it out.
func (c *dataChange) keep(ctx context.Context, collection string, item Item, sameEdit bool) error {
	if sameEdit && c.actor == item.UpdatedBy && strings.HasPrefix(c.actor, "user") && c.now.Sub(item.UpdatedAt) < burstWindow {
		result, err := c.ExecContext(ctx, `UPDATE project_item_history SET replaced_by = ?
			WHERE project_id = ? AND collection = ? AND id = ? AND replaced_by = ?`,
			c.revision, c.projectID, collection, item.ID, item.Version)
		if err != nil {
			return errors.Wrap(err, "failed to extend an item's history")
		}
		if count, err := result.RowsAffected(); err != nil || count > 0 {
			return errors.Wrap(err, "failed to inspect an item's history")
		}
	}
	_, err := c.ExecContext(ctx, `INSERT INTO project_item_history
		(project_id, collection, id, version, data, updated_by, replaced_by, replaced_by_actor, replaced_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.projectID, collection, item.ID, item.Version, string(item.Data), item.UpdatedBy, c.revision, c.actor, c.now)
	if err != nil {
		return errors.Wrap(err, "failed to keep an item's earlier value")
	}
	_, err = c.ExecContext(ctx, `DELETE FROM project_item_history
		WHERE project_id = ? AND collection = ? AND id = ? AND version NOT IN (
			SELECT version FROM project_item_history WHERE project_id = ? AND collection = ? AND id = ?
			ORDER BY version DESC LIMIT ?
		)`, c.projectID, collection, item.ID, c.projectID, collection, item.ID, maxHistoryPerItem)
	return errors.Wrap(err, "failed to trim an item's history")
}

// save writes an item's next value, creating the item when current is nil.
func (c *dataChange) save(ctx context.Context, collection, id string, current *Item, data []byte, sameEdit bool) error {
	c.saved = true
	if current == nil {
		_, err := c.ExecContext(ctx, `INSERT INTO project_items
			(project_id, collection, id, data, version, updated_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, c.projectID, collection, id, string(data), c.revision, c.actor, c.now, c.now)
		return errors.Wrap(err, "failed to create an item")
	}
	if err := c.keep(ctx, collection, *current, sameEdit); err != nil {
		return err
	}
	_, err := c.ExecContext(ctx, `UPDATE project_items SET data = ?, version = ?, updated_by = ?, updated_at = ?
		WHERE project_id = ? AND collection = ? AND id = ?`,
		string(data), c.revision, c.actor, c.now, c.projectID, collection, id)
	return errors.Wrap(err, "failed to update an item")
}

func (c *dataChange) remove(ctx context.Context, collection string, item Item) error {
	c.saved = true
	if err := c.keep(ctx, collection, item, false); err != nil {
		return err
	}
	_, err := c.ExecContext(ctx, "DELETE FROM project_items WHERE project_id = ? AND collection = ? AND id = ?", c.projectID, collection, item.ID)
	return errors.Wrap(err, "failed to delete an item")
}

// Apply creates and updates items, after an optional change to what they mean.
// Leaving out a version means create; giving one means update that version.
func (s *Store) Apply(ctx context.Context, projectID, actor string, request ApplyRequest) (ApplyResult, error) {
	result := ApplyResult{Items: []ItemVersion{}}
	if err := validateCollectionName(request.Collection); err != nil {
		return result, err
	}
	if request.Definition == nil && len(request.Items) == 0 {
		return result, Invalidf("give items, a definition, or both")
	}
	if len(request.Items) > maxChangesPerRequest {
		return result, Invalidf("one request can change at most %d items", maxChangesPerRequest)
	}
	err := s.changeData(ctx, projectID, actor, func(change *dataChange) error {
		var conflicts []Conflict
		collection := Collection{}
		if request.Definition == nil {
			var err error
			if collection, err = findCollection(ctx, change, projectID, request.Collection); err != nil {
				return err
			}
		} else {
			conflict, err := change.define(ctx, request.Collection, *request.Definition, &collection, &result)
			if err != nil {
				return err
			}
			if conflict != nil {
				return &ConflictError{Conflicts: []Conflict{*conflict}}
			}
		}
		schema, err := compileSchema(collection.Schema)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, next := range request.Items {
			if next.ID == "" && next.Version == 0 && next.Restore == 0 {
				next.ID = strings.ToLower(rand.Text()[:12])
			}
			if err := validateItemID(next.ID); err != nil {
				return err
			}
			if seen[next.ID] {
				return Invalidf("item %q appears twice in one request", next.ID)
			}
			seen[next.ID] = true
			version, conflict, err := change.applyItem(ctx, request.Collection, next, schema)
			if err != nil {
				return err
			}
			if conflict != nil {
				conflicts = append(conflicts, *conflict)
			}
			result.Items = append(result.Items, ItemVersion{ID: next.ID, Version: version})
		}
		if len(conflicts) > 0 {
			return &ConflictError{Conflicts: conflicts}
		}
		return nil
	})
	return result, err
}

// define creates or updates a collection's definition and leaves the saved one
// in collection.
func (c *dataChange) define(ctx context.Context, name string, next DefinitionChange, collection *Collection, result *ApplyResult) (*Conflict, error) {
	err := c.GetContext(ctx, collection, selectCollections+" AND name = ?", c.projectID, name)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, errors.Wrap(err, "failed to load the collection")
	}
	next.Description = strings.TrimSpace(next.Description)
	switch {
	case exists && collection.DeletedAt != nil:
		return nil, deletedCollectionError(*collection)
	case !exists && next.Version != 0:
		_, err := findCollection(ctx, c, c.projectID, name)
		return nil, err
	case exists && next.Version != collection.Version:
		reason := "the definition of " + name + " changed since you read it"
		if next.Version == 0 {
			reason = "the collection " + name + " already exists; use it, or give its definition's version to change what it means"
		}
		return &Conflict{Collection: name, Reason: reason, Definition: collection}, nil
	case !exists && next.Description == "":
		return nil, Invalidf("a new collection needs a description that tells every agent what an item means")
	case len(next.Description) > maxDescriptionBytes:
		return nil, Invalidf("a description can have at most %d KiB", maxDescriptionBytes>>10)
	}
	before := *collection
	collection.Name = name
	if next.Description != "" {
		collection.Description = next.Description
	}
	if next.Schema != nil {
		collection.Schema = nil
		if len(next.Schema) > 0 {
			if collection.Schema, err = encodeObject(next.Schema); err != nil {
				return nil, err
			}
		}
		if len(collection.Schema) > maxSchemaBytes {
			return nil, Invalidf("a schema can have at most %d KiB", maxSchemaBytes>>10)
		}
	}
	if !exists || collection.Description != before.Description || !bytes.Equal(collection.Schema, before.Schema) {
		c.saved = true
		collection.Version = c.revision
		_, err = c.ExecContext(ctx, `INSERT INTO project_collections
			(project_id, name, description, schema_json, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(project_id, name) DO UPDATE SET description = excluded.description,
				schema_json = excluded.schema_json, version = excluded.version, updated_at = excluded.updated_at`,
			c.projectID, name, collection.Description, string(collection.Schema), c.revision, c.now, c.now)
		if err != nil {
			return nil, errors.Wrap(err, "failed to save the definition")
		}
	}
	result.Definition = &DefinitionVersion{Version: collection.Version}
	if !exists {
		result.Collections, err = collectionNames(ctx, c, c.projectID, name)
		return nil, err
	}
	result.Definition.NotMatching, err = c.countNotMatching(ctx, *collection)
	return nil, err
}

func (c *dataChange) countNotMatching(ctx context.Context, collection Collection) (int, error) {
	schema, err := compileSchema(collection.Schema)
	if err != nil || schema.compiled == nil {
		return 0, err
	}
	var values []string
	if err := c.SelectContext(ctx, &values, "SELECT data FROM project_items WHERE project_id = ? AND collection = ?", c.projectID, collection.Name); err != nil {
		return 0, errors.Wrap(err, "failed to check existing items")
	}
	count := 0
	for _, value := range values {
		if schema.check([]byte(value)) != "" {
			count++
		}
	}
	return count, nil
}

func (c *dataChange) applyItem(ctx context.Context, collection string, next ItemChange, schema itemSchema) (int64, *Conflict, error) {
	if (next.Data == nil) == (next.Restore == 0) {
		return 0, nil, Invalidf("item %q needs either data or restore", next.ID)
	}
	current, err := findItem(ctx, c, c.projectID, collection, next.ID)
	if err != nil {
		return 0, nil, err
	}
	if conflict := versionConflict(collection, next.ID, next.Version, current); conflict != nil {
		return 0, conflict, nil
	}
	var data []byte
	if next.Restore != 0 {
		err := c.GetContext(ctx, &data, `SELECT data FROM project_item_history
			WHERE project_id = ? AND collection = ? AND id = ? AND version = ?`, c.projectID, collection, next.ID, next.Restore)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil, Invalidf("item %q has no earlier version %d; read its history to see the ones that are kept", next.ID, next.Restore)
		}
		if err != nil {
			return 0, nil, errors.Wrap(err, "failed to load an earlier value")
		}
	} else {
		fields := map[string]any{}
		if current != nil {
			if fields, err = decodeObject(current.Data); err != nil {
				return 0, nil, err
			}
		}
		if data, err = encodeObject(mergePatch(fields, next.Data)); err != nil {
			return 0, nil, err
		}
	}
	// A change that changes nothing only checks the item's version.
	if current != nil && bytes.Equal(data, current.Data) {
		return current.Version, nil, nil
	}
	if len(data) > maxItemBytes {
		return 0, nil, Invalidf("item %q is %d KiB; one item can have at most %d KiB", next.ID, len(data)>>10, maxItemBytes>>10)
	}
	if problems := schema.check(data); problems != "" {
		return 0, nil, Invalidf("item %q does not match the definition of %s: %s", next.ID, collection, problems)
	}
	return c.revision, nil, c.save(ctx, collection, next.ID, current, data, next.Restore == 0)
}

func versionConflict(collection, id string, version int64, current *Item) *Conflict {
	conflict := Conflict{Collection: collection, ID: id, Item: current}
	switch {
	case current == nil && version == 0, current != nil && current.Version == version:
		return nil
	case current == nil:
		conflict.Reason = "item " + id + " does not exist; it may have been deleted"
	case version == 0:
		conflict.Reason = "item " + id + " already exists"
	default:
		conflict.Reason = "item " + id + " changed since you read it"
	}
	return &conflict
}

// DeleteItems deletes items at the versions their sender read.
func (s *Store) DeleteItems(ctx context.Context, projectID, actor string, request DeleteRequest) (DeleteResult, error) {
	result := DeleteResult{Deleted: []string{}}
	if len(request.Items) == 0 || len(request.Items) > maxChangesPerRequest {
		return result, Invalidf("one request deletes between 1 and %d items", maxChangesPerRequest)
	}
	err := s.changeData(ctx, projectID, actor, func(change *dataChange) error {
		if _, err := findCollection(ctx, change, projectID, request.Collection); err != nil {
			return err
		}
		var conflicts []Conflict
		for _, item := range request.Items {
			if slices.Contains(result.Deleted, item.ID) {
				return Invalidf("item %q appears twice in one request", item.ID)
			}
			current, err := findItem(ctx, change, projectID, request.Collection, item.ID)
			if err != nil {
				return err
			}
			if item.Version == 0 {
				return Invalidf("give the version of item %q that you read", item.ID)
			}
			if conflict := versionConflict(request.Collection, item.ID, item.Version, current); conflict != nil {
				conflicts = append(conflicts, *conflict)
				continue
			}
			if err := change.remove(ctx, request.Collection, *current); err != nil {
				return err
			}
			result.Deleted = append(result.Deleted, item.ID)
		}
		if len(conflicts) > 0 {
			return &ConflictError{Conflicts: conflicts}
		}
		return nil
	})
	return result, err
}

// SetCollectionDeleted hides a collection with its items, or brings it back.
// A hidden collection is removed for good when its history would expire.
func (s *Store) SetCollectionDeleted(ctx context.Context, projectID, name string, deleted bool) error {
	return s.changeData(ctx, projectID, "", func(change *dataChange) error {
		var deletedAt any
		if deleted {
			deletedAt = change.now
		}
		result, err := change.ExecContext(ctx, `UPDATE project_collections SET deleted_at = ?
			WHERE project_id = ? AND name = ? AND (deleted_at IS NULL) = ?`, deletedAt, projectID, name, deleted)
		if err != nil {
			return errors.Wrap(err, "failed to change the collection")
		}
		count, err := result.RowsAffected()
		if err != nil {
			return errors.Wrap(err, "failed to inspect the collection change")
		}
		if count == 0 {
			return Invalidf("there is no such collection %q; it may have changed or expired", name)
		}
		change.saved = true
		return nil
	})
}

// Changes lists recent requests that changed items, newest first.
func (s *Store) Changes(ctx context.Context, projectID string) ([]Change, error) {
	if _, err := s.Get(ctx, projectID); err != nil {
		return nil, err
	}
	rows, err := changedItems(ctx, s.db.Reader, projectID, ` WHERE revision IN (
		SELECT DISTINCT revision FROM changed ORDER BY revision DESC LIMIT 50
	) ORDER BY revision DESC, changed.collection, title`, nil)
	if err != nil {
		return nil, err
	}
	changes := []Change{}
	for _, row := range rows {
		if len(changes) == 0 || changes[len(changes)-1].Revision != row.Revision {
			changes = append(changes, Change{Revision: row.Revision, At: row.At, By: row.Actor})
		}
		latest := &changes[len(changes)-1]
		latest.Items = append(latest.Items, row.ChangedItem)
	}
	return changes, nil
}

func changedItems(ctx context.Context, queryer sqlx.ExtContext, projectID, filter string, arguments map[string]any) ([]changeRow, error) {
	named := map[string]any{"project": projectID, "since": time.Now().UTC().Add(-historyRetention)}
	for name, value := range arguments {
		named[name] = value
	}
	query, values, err := sqlx.Named(selectChanges+filter, named)
	if err != nil {
		return nil, errors.Wrap(err, "failed to prepare the list of changes")
	}
	var rows []changeRow
	err = sqlx.SelectContext(ctx, queryer, &rows, query, values...)
	return rows, errors.Wrap(err, "failed to list changes")
}

// Undo reverses one request as a new change: it restores the items that the
// request updated or deleted and deletes those it created. Items that changed
// since are left alone.
func (s *Store) Undo(ctx context.Context, projectID, actor string, revision int64) (UndoResult, error) {
	result := UndoResult{Restored: []ChangedItem{}, Deleted: []ChangedItem{}, Skipped: []ChangedItem{}}
	err := s.changeData(ctx, projectID, actor, func(change *dataChange) error {
		rows, err := changedItems(ctx, change, projectID, " WHERE revision = :revision ORDER BY changed.collection, title",
			map[string]any{"revision": revision})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return Invalidf("this change can no longer be undone; its items changed since, or its history expired")
		}
		schemas := map[string]itemSchema{}
		for _, row := range rows {
			current, err := findItem(ctx, change, projectID, row.Collection, row.ID)
			if err != nil {
				return err
			}
			if row.Action == "created" {
				// The query lists a creation only while the item is unchanged.
				if err := change.remove(ctx, row.Collection, *current); err != nil {
					return err
				}
				result.Deleted = append(result.Deleted, row.ChangedItem)
				continue
			}
			unchanged := current != nil && current.Version == revision
			if row.Action == "deleted" && current == nil {
				// It may have come back and been deleted again since.
				var latest int64
				err := change.GetContext(ctx, &latest, `SELECT MAX(version) FROM project_item_history
					WHERE project_id = ? AND collection = ? AND id = ?`, projectID, row.Collection, row.ID)
				if err != nil {
					return errors.Wrap(err, "failed to check a deleted item")
				}
				unchanged = latest == row.Version
			}
			schema, loaded := schemas[row.Collection]
			if !loaded {
				collection, err := findCollection(ctx, change, projectID, row.Collection)
				if err != nil {
					return err
				}
				if schema, err = compileSchema(collection.Schema); err != nil {
					return err
				}
				schemas[row.Collection] = schema
			}
			if !unchanged || schema.check(row.Data) != "" {
				result.Skipped = append(result.Skipped, row.ChangedItem)
				continue
			}
			if err := change.save(ctx, row.Collection, row.ID, current, row.Data, false); err != nil {
				return err
			}
			result.Restored = append(result.Restored, row.ChangedItem)
		}
		return nil
	})
	return result, err
}

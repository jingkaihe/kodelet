package projects

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"
)

const selectCollections = `SELECT name, version, description, CAST(schema_json AS BLOB) AS schema_json, deleted_at, (
		SELECT COUNT(*) FROM project_items item
		WHERE item.project_id = project_collections.project_id AND item.collection = project_collections.name
	) AS count
	FROM project_collections WHERE project_id = ?`

const selectCollection = selectCollections + " AND name = ?"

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
	collection, err := find[Collection](ctx, queryer, selectCollection, projectID, name)
	switch {
	case err != nil:
		return Collection{}, err
	case collection != nil && collection.DeletedAt != nil:
		return Collection{}, deletedCollectionError(*collection)
	case collection != nil:
		return *collection, nil
	}
	others, err := collectionNames(ctx, queryer, projectID, name)
	if err != nil {
		return Collection{}, err
	}
	if len(others) == 0 {
		others = []string{"none yet"}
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
	return find[Item](ctx, queryer, selectItems+" AND id = ?", projectID, collection, id)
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
	// conflicts refuse the request once all of them are known.
	conflicts []Conflict
}

// changeData runs one request that changes project data. All of it is saved, or
// none. A request that saves nothing takes no revision.
func (s *Store) changeData(ctx context.Context, projectID, actor string, apply func(*dataChange) error) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin changing project data")
	}
	defer tx.Rollback()
	saved, err := changeDataIn(ctx, tx, projectID, actor, apply)
	if err != nil || !saved {
		return err
	}
	return errors.Wrap(tx.Commit(), "failed to save project data")
}

// changeDataIn is changeData in the caller's transaction.
func changeDataIn(ctx context.Context, tx *sqlx.Tx, projectID, actor string, apply func(*dataChange) error) (saved bool, err error) {
	change := &dataChange{Tx: tx, projectID: projectID, actor: actor, now: time.Now().UTC()}
	expired := change.now.Add(-historyRetention)
	for _, statement := range []string{
		"DELETE FROM project_item_history WHERE replaced_at < ?",
		"DELETE FROM project_collections WHERE deleted_at < ?",
	} {
		if _, err := tx.ExecContext(ctx, statement, expired); err != nil {
			return false, errors.Wrap(err, "failed to remove expired project data")
		}
	}
	change.revision, err = load[int64](ctx, tx, ErrNotFound, "UPDATE projects SET revision = revision + 1 WHERE id = ? RETURNING revision", projectID)
	if err != nil {
		return false, err
	}
	if err := apply(change); err != nil {
		return false, err
	}
	if len(change.conflicts) > 0 {
		return false, &ConflictError{Conflicts: change.conflicts}
	}
	if !change.saved {
		return false, nil
	}
	return true, change.checkLimits(ctx)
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
	if err := validateName("collection", request.Collection); err != nil {
		return result, err
	}
	if request.Definition == nil && len(request.Items) == 0 {
		return result, Invalidf("give items, a definition, or both")
	}
	if len(request.Items) > maxChangesPerRequest {
		return result, Invalidf("one request can change at most %d items", maxChangesPerRequest)
	}
	err := s.changeData(ctx, projectID, actor, func(change *dataChange) error {
		var collection Collection
		var err error
		if request.Definition == nil {
			collection, err = findCollection(ctx, change, projectID, request.Collection)
		} else {
			collection, err = change.define(ctx, request.Collection, *request.Definition, &result)
		}
		if err != nil {
			return err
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
			version, err := change.applyItem(ctx, request.Collection, next, schema)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, ItemVersion{ID: next.ID, Version: version})
		}
		return nil
	})
	return result, err
}

// define creates or updates a collection's definition and returns it as saved.
func (c *dataChange) define(ctx context.Context, name string, next DefinitionChange, result *ApplyResult) (Collection, error) {
	current, err := find[Collection](ctx, c, selectCollection, c.projectID, name)
	if err != nil {
		return Collection{}, err
	}
	next.Description = strings.TrimSpace(next.Description)
	switch {
	case current == nil && next.Version != 0, current != nil && current.DeletedAt != nil:
		// Its error explains why there is no such collection.
		return findCollection(ctx, c, c.projectID, name)
	case current != nil && next.Version != current.Version:
		reason := "the definition of " + name + " changed since you read it"
		if next.Version == 0 {
			reason = "the collection " + name + " already exists; use it, or give its definition's version to change what it means"
		}
		return Collection{}, &ConflictError{Conflicts: []Conflict{{Collection: name, Reason: reason, Definition: current}}}
	case current == nil && next.Description == "":
		return Collection{}, Invalidf("a new collection needs a description that tells every agent what an item means")
	case len(next.Description) > maxDescriptionBytes:
		return Collection{}, Invalidf("a description can have at most %d KiB", maxDescriptionBytes>>10)
	}
	collection := Collection{Name: name}
	if current != nil {
		collection = *current
	}
	if next.Description != "" {
		collection.Description = next.Description
	}
	if next.Schema != nil {
		collection.Schema = nil
		if len(next.Schema) > 0 {
			if collection.Schema, err = encodeObject(next.Schema); err != nil {
				return Collection{}, err
			}
		}
		if len(collection.Schema) > maxSchemaBytes {
			return Collection{}, Invalidf("a schema can have at most %d KiB", maxSchemaBytes>>10)
		}
	}
	if current == nil || collection.Description != current.Description || !bytes.Equal(collection.Schema, current.Schema) {
		c.saved = true
		collection.Version = c.revision
		_, err = c.ExecContext(ctx, `INSERT INTO project_collections
			(project_id, name, description, schema_json, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(project_id, name) DO UPDATE SET description = excluded.description,
				schema_json = excluded.schema_json, version = excluded.version, updated_at = excluded.updated_at`,
			c.projectID, name, collection.Description, string(collection.Schema), c.revision, c.now, c.now)
		if err != nil {
			return Collection{}, errors.Wrap(err, "failed to save the definition")
		}
	}
	result.Definition = &DefinitionVersion{Version: collection.Version}
	if current == nil {
		result.Collections, err = collectionNames(ctx, c, c.projectID, name)
	} else {
		result.Definition.NotMatching, err = c.countNotMatching(ctx, collection)
	}
	return collection, err
}

// defineMissing creates the collections that a project lacks and names them.
func defineMissing(ctx context.Context, tx *sqlx.Tx, projectID, actor string, collections []panels.Collection) ([]string, error) {
	var missing []panels.Collection
	for _, collection := range collections {
		if err := validateName("collection", collection.Name); err != nil {
			return nil, err
		}
		current, err := find[Collection](ctx, tx, selectCollection, projectID, collection.Name)
		if err != nil {
			return nil, err
		}
		if current == nil || current.DeletedAt != nil {
			missing = append(missing, collection)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	created := make([]string, 0, len(missing))
	_, err := changeDataIn(ctx, tx, projectID, actor, func(change *dataChange) error {
		for _, next := range missing {
			definition := DefinitionChange{Description: next.Description, Schema: next.Schema}
			collection, err := change.define(ctx, next.Name, definition, &ApplyResult{})
			if err != nil {
				return err
			}
			if _, err := compileSchema(collection.Schema); err != nil {
				return err
			}
			created = append(created, next.Name)
		}
		return nil
	})
	return created, err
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

// applyItem saves one change and returns the item's version.
func (c *dataChange) applyItem(ctx context.Context, collection string, next ItemChange, schema itemSchema) (int64, error) {
	if (next.Data == nil) == (next.Restore == 0) {
		return 0, Invalidf("item %q needs either data or restore", next.ID)
	}
	current, matches, err := c.itemAt(ctx, collection, next.ID, next.Version)
	if err != nil || !matches {
		return 0, err
	}
	var data []byte
	if next.Restore != 0 {
		data, err = load[[]byte](
			ctx, c, Invalidf("item %q has no earlier version %d; read its history to see the ones that are kept", next.ID, next.Restore),
			"SELECT data FROM project_item_history WHERE project_id = ? AND collection = ? AND id = ? AND version = ?",
			c.projectID, collection, next.ID, next.Restore,
		)
	} else {
		fields := map[string]any{}
		if current != nil {
			if fields, err = decodeObject(current.Data); err != nil {
				return 0, err
			}
		}
		data, err = encodeObject(mergePatch(fields, next.Data))
	}
	if err != nil {
		return 0, err
	}
	// A change that changes nothing only checks the item's version.
	if current != nil && bytes.Equal(data, current.Data) {
		return current.Version, nil
	}
	if len(data) > maxItemBytes {
		return 0, Invalidf("item %q is %d KiB; one item can have at most %d KiB", next.ID, len(data)>>10, maxItemBytes>>10)
	}
	if problems := schema.check(data); problems != "" {
		return 0, Invalidf("item %q does not match the definition of %s: %s", next.ID, collection, problems)
	}
	return c.revision, c.save(ctx, collection, next.ID, current, data, next.Restore == 0)
}

// itemAt returns an item, nil when there is none. Unless it matches the version
// that its sender read, it is a conflict.
func (c *dataChange) itemAt(ctx context.Context, collection, id string, version int64) (current *Item, matches bool, err error) {
	current, err = findItem(ctx, c, c.projectID, collection, id)
	conflict := Conflict{Collection: collection, ID: id, Item: current}
	switch {
	case err != nil:
		return nil, false, err
	case current == nil && version == 0, current != nil && current.Version == version:
		return current, true, nil
	case current == nil:
		conflict.Reason = "item " + id + " does not exist; it may have been deleted"
	case version == 0:
		conflict.Reason = "item " + id + " already exists"
	default:
		conflict.Reason = "item " + id + " changed since you read it"
	}
	c.conflicts = append(c.conflicts, conflict)
	return current, false, nil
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
		for _, item := range request.Items {
			if slices.Contains(result.Deleted, item.ID) {
				return Invalidf("item %q appears twice in one request", item.ID)
			}
			if item.Version == 0 {
				return Invalidf("give the version of item %q that you read", item.ID)
			}
			current, matches, err := change.itemAt(ctx, request.Collection, item.ID, item.Version)
			if err != nil {
				return err
			}
			if !matches {
				continue
			}
			if err := change.remove(ctx, request.Collection, *current); err != nil {
				return err
			}
			result.Deleted = append(result.Deleted, item.ID)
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
		_, err := load[string](ctx, change, Invalidf("there is no such collection %q; it may have changed or expired", name),
			`UPDATE project_collections SET deleted_at = ?
			WHERE project_id = ? AND name = ? AND (deleted_at IS NULL) = ? RETURNING name`, deletedAt, projectID, name, deleted)
		change.saved = err == nil
		return err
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

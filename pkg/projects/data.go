package projects

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Limits keep project data small enough to load whole into a page.
const (
	maxItemBytes          = 64 << 10
	maxCollectionItems    = 1000
	maxCollections        = 20
	maxDataBytes          = 10 << 20
	maxChangesPerRequest  = 200
	maxDescriptionBytes   = 4 << 10
	maxSchemaBytes        = 64 << 10
	maxHistoryPerItem     = 50
	historyRetention      = 30 * 24 * time.Hour
	defaultItemsPerAnswer = 50
	maxItemsPerAnswer     = 200
	// MaxAgentAnswerBytes bounds the items one tool call puts in a model's context.
	MaxAgentAnswerBytes = 128 << 10
	// burstWindow is how soon a user's next change to an item counts as the same edit.
	burstWindow = time.Minute
)

var (
	collectionNamePattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")
	itemIDPattern         = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$")
)

// InvalidError reports a request that its sender can correct.
type InvalidError struct{ message string }

func (e *InvalidError) Error() string { return e.message }

// Invalidf returns an InvalidError.
func Invalidf(format string, args ...any) error {
	return &InvalidError{message: fmt.Sprintf(format, args...)}
}

// ConflictError reports a request refused because something it changes is not at
// the version its sender read. Nothing in the request was saved.
type ConflictError struct {
	Conflicts []Conflict `json:"conflicts"`
}

// Conflict is one refused change, with the current state when there is one.
type Conflict struct {
	Collection string      `json:"collection,omitempty"`
	ID         string      `json:"id,omitempty"`
	Reason     string      `json:"reason"`
	Item       *Item       `json:"item,omitempty"`
	Definition *Collection `json:"definition,omitempty"`
	Panel      *Panel      `json:"panel,omitempty"`
}

func (e *ConflictError) Error() string {
	reasons := make([]string, len(e.Conflicts))
	for i, conflict := range e.Conflicts {
		reasons[i] = conflict.Reason
	}
	return "nothing was saved: " + strings.Join(reasons, "; ")
}

// Collection is a named set of items, with what its items mean.
type Collection struct {
	Name        string          `db:"name" json:"name"`
	Version     int64           `db:"version" json:"version"`
	Description string          `db:"description" json:"description"`
	Schema      json.RawMessage `db:"schema_json" json:"schema,omitempty"`
	Count       int             `db:"count" json:"count"`
	DeletedAt   *time.Time      `db:"deleted_at" json:"deleted_at,omitempty"`
}

// Item is one JSON object in a collection. A deleted item has only history.
type Item struct {
	ID             string          `db:"id" json:"id"`
	Version        int64           `db:"version" json:"version,omitempty"`
	Data           json.RawMessage `db:"data" json:"data,omitempty"`
	UpdatedBy      string          `db:"updated_by" json:"updated_by,omitempty"`
	CreatedAt      time.Time       `db:"created_at" json:"-"`
	UpdatedAt      time.Time       `db:"updated_at" json:"updated_at,omitzero"`
	History        []EarlierValue  `db:"-" json:"history,omitempty"`
	HistoryOmitted int             `db:"-" json:"history_omitted,omitempty"`
	RowID          int64           `db:"rowid" json:"-"`
}

// EarlierValue is a value that a later change replaced or deleted.
type EarlierValue struct {
	Version    int64           `db:"version" json:"version"`
	Data       json.RawMessage `db:"data" json:"data"`
	UpdatedBy  string          `db:"updated_by" json:"updated_by"`
	ReplacedAt time.Time       `db:"replaced_at" json:"replaced_at"`
}

// DescribeRequest asks for one collection, or all of them.
type DescribeRequest struct {
	Collection string `json:"collection,omitempty" jsonschema:"description=Describe one collection. Omit it to list them all."`
}

// Description lists a project's collections.
type Description struct {
	Project     string       `json:"project"`
	Collections []Collection `json:"collections"`
}

// GetRequest selects items from one collection.
type GetRequest struct {
	Collection string         `json:"collection" jsonschema:"description=The collection to read."`
	IDs        []string       `json:"ids,omitempty" jsonschema:"description=Read only these items."`
	Where      map[string]any `json:"where,omitempty" jsonschema:"description=Return only items whose top-level fields equal these values\\, for example {\"status\": \"open\"}. null matches a missing field."`
	History    bool           `json:"history,omitempty" jsonschema:"description=With ids: also return earlier values\\, including those of deleted items."`
	Limit      int            `json:"limit,omitempty" jsonschema:"description=The most items to return. 50 by default\\, at most 200."`
	Cursor     string         `json:"cursor,omitempty" jsonschema:"description=next from the previous answer\\, to continue after it."`
}

// GetResult is one page of items in the order they were created.
type GetResult struct {
	Items   []Item   `json:"items"`
	Missing []string `json:"missing,omitempty"`
	Next    string   `json:"next,omitempty"`
}

// ApplyRequest creates and updates items, and optionally their definition.
type ApplyRequest struct {
	Collection string            `json:"collection" jsonschema:"description=The collection to change: lowercase letters\\, numbers and dashes."`
	Definition *DefinitionChange `json:"definition,omitempty" jsonschema:"description=Creates the collection\\, or updates what it means."`
	Items      []ItemChange      `json:"items,omitempty" jsonschema:"maxItems=200,description=Items to create\\, update or restore. All are saved\\, or none."`
}

// DefinitionChange creates a definition, or with a version updates it.
type DefinitionChange struct {
	Version     int64          `json:"version,omitempty" jsonschema:"description=The definition's version you read. Omit it only to create the collection."`
	Description string         `json:"description,omitempty" jsonschema:"description=What an item means and how to use its fields\\, for every agent that finds it later. Required for a new collection."`
	Schema      map[string]any `json:"schema,omitempty" jsonschema:"description=A JSON Schema that every item must match. Omit it to keep the current one. {} removes it."`
}

// ItemChange creates an item, or with a version updates it.
type ItemChange struct {
	ID      string         `json:"id,omitempty" jsonschema:"description=Omit it to have an ID generated for a new item."`
	Version int64          `json:"version,omitempty" jsonschema:"description=The item's version you read. Omit it only to create an item or restore a deleted one."`
	Data    map[string]any `json:"data,omitempty" jsonschema:"description=The fields to set. An update leaves out what does not change; null removes a field and a list is replaced whole. {} only checks that the item is still at this version."`
	Restore int64          `json:"restore,omitempty" jsonschema:"description=Instead of data: the earlier version whose value to bring back."`
}

// ApplyResult reports the saved versions in the order they were sent.
type ApplyResult struct {
	Items      []ItemVersion      `json:"items"`
	Definition *DefinitionVersion `json:"definition,omitempty"`
	// Collections names the others when this one is new, so a duplicate is noticed.
	Collections []string `json:"collections,omitempty"`
}

// ItemVersion identifies one item at one version.
type ItemVersion struct {
	ID      string `json:"id" jsonschema:"description=The item's ID."`
	Version int64  `json:"version" jsonschema:"description=The item's version you read."`
}

// DefinitionVersion reports a saved definition, and how many existing items do
// not match its schema. Those stay until they are next changed.
type DefinitionVersion struct {
	Version     int64 `json:"version"`
	NotMatching int   `json:"not_matching"`
}

// DeleteRequest deletes items.
type DeleteRequest struct {
	Collection string        `json:"collection" jsonschema:"description=The collection to delete from."`
	Items      []ItemVersion `json:"items" jsonschema:"minItems=1,maxItems=200,description=The items to delete. All are deleted\\, or none."`
}

// DeleteResult lists deleted items.
type DeleteResult struct {
	Deleted []string `json:"deleted"`
}

// Change describes one request that changed items, newest first in lists.
type Change struct {
	Revision int64         `json:"revision"`
	At       time.Time     `json:"at"`
	By       string        `json:"by"`
	Items    []ChangedItem `json:"items"`
}

// ChangedItem is one item that a request created, updated or deleted.
type ChangedItem struct {
	Collection string `db:"collection" json:"collection"`
	ID         string `db:"id" json:"id"`
	Action     string `db:"action" json:"action"`
	Title      string `db:"title" json:"title"`
}

// UndoResult reports what an undo saved, and which items it left alone because
// they changed since.
type UndoResult struct {
	Restored []ChangedItem `json:"restored"`
	Deleted  []ChangedItem `json:"deleted"`
	Skipped  []ChangedItem `json:"skipped"`
}

// UserActor and ConversationActor say who made a change.
func UserActor(name string) string {
	if name = strings.TrimSpace(name); name == "" {
		return "user"
	}
	return "user:" + name
}

// ConversationActor names the conversation whose agent made a change.
func ConversationActor(id string) string { return "conversation:" + id }

func validateCollectionName(name string) error {
	if !collectionNamePattern.MatchString(name) {
		return Invalidf("%q is not a collection name; use up to 63 lowercase letters, numbers and dashes", name)
	}
	return nil
}

func validateItemID(id string) error {
	if !itemIDPattern.MatchString(id) {
		return Invalidf("%q is not an item ID; use up to 128 letters, numbers and . _ : -", id)
	}
	return nil
}

// decodeObject keeps numbers exactly as they were written.
func decodeObject(data []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, errors.Wrap(err, "failed to read a stored item")
	}
	return object, nil
}

// encodeObject sorts fields, so equal values have equal bytes.
func encodeObject(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, errors.Wrap(err, "failed to encode project data")
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// mergePatch applies an RFC 7396 JSON Merge Patch to an object.
func mergePatch(target, patch map[string]any) map[string]any {
	merged := make(map[string]any, len(target)+len(patch))
	for field, value := range target {
		merged[field] = value
	}
	for field, value := range patch {
		switch value := value.(type) {
		case nil:
			delete(merged, field)
		case map[string]any:
			nested, _ := merged[field].(map[string]any)
			merged[field] = mergePatch(nested, value)
		default:
			merged[field] = value
		}
	}
	return merged
}

// itemSchema checks items against a collection's schema. The zero value
// accepts everything.
type itemSchema struct{ compiled *jsonschema.Schema }

func compileSchema(raw []byte) (itemSchema, error) {
	if len(raw) == 0 {
		return itemSchema{}, nil
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return itemSchema{}, Invalidf("the schema is not valid JSON: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	// Local references work, but a schema may not load files or addresses.
	compiler.UseLoader(nil)
	const location = "urn:kodelet:collection"
	if err := compiler.AddResource(location, document); err != nil {
		return itemSchema{}, Invalidf("the schema cannot be used: %v", err)
	}
	compiled, err := compiler.Compile(location)
	if err != nil {
		return itemSchema{}, Invalidf("the schema cannot be used: %v", err)
	}
	return itemSchema{compiled: compiled}, nil
}

// check describes how data fails to match, naming each field, or returns "".
func (s itemSchema) check(data []byte) string {
	if s.compiled == nil {
		return ""
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err == nil {
		err = s.compiled.Validate(value)
	}
	if err == nil {
		return ""
	}
	// The first line names only the schema's internal address.
	_, problems, found := strings.Cut(err.Error(), "\n")
	if !found {
		problems = err.Error()
	}
	if len(problems) > 1000 {
		problems = strings.ToValidUTF8(problems[:1000], "") + "…"
	}
	return strings.ReplaceAll(strings.TrimPrefix(problems, "- "), "\n- ", "; ")
}

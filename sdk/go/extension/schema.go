package extension

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jingkaihe/kodelet/sdk/go/internal/jsonrpc"
)

var (
	rawMessageType = reflect.TypeFor[json.RawMessage]()
	anyMapType     = reflect.TypeFor[map[string]any]()
	anyType        = reflect.TypeFor[any]()
)

// inputSchema is an advertised JSON Schema plus an optional validator.
type inputSchema struct {
	document map[string]any
	resolved *jsonschema.Resolved
}

// Tools and commands validate inferred inputs only. Unlike RPC schemas,
// they collapse nullable unions to match hand-written argument schemas.
func agentInputSchema[In any](kind, name string, override map[string]any) *inputSchema {
	t := reflect.TypeFor[In]()
	if override != nil || t == rawMessageType || t == anyMapType || t == anyType {
		return &inputSchema{document: mustCloneMap(override)}
	}
	schema, err := inferSchema(t, true)
	if err != nil {
		panic(fmt.Sprintf("extension: %s %q input schema: %v", kind, name, err))
	}
	return schema
}

func inferSchema(t reflect.Type, collapseNullable bool) (*inputSchema, error) {
	schema, err := jsonschema.ForType(t, &jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*jsonschema.Schema{rawMessageType: {}},
	})
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if document == nil {
		return nil, fmt.Errorf("schema for %s is not an object", t)
	}
	if collapseNullable {
		normalizeSchema(document)
	}
	return newValidatedSchema(document)
}

func newValidatedSchema(document map[string]any) (*inputSchema, error) {
	data, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	var normalized jsonschema.Schema
	if err := json.Unmarshal(data, &normalized); err != nil {
		return nil, err
	}
	resolved, err := normalized.Resolve(nil)
	if err != nil {
		return nil, err
	}
	return &inputSchema{document: document, resolved: resolved}, nil
}

var schemaMapKeywords = []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas"}

var schemaKeywords = []string{
	"items", "additionalProperties", "not", "if", "then", "else", "contains",
	"propertyNames", "unevaluatedItems", "unevaluatedProperties", "additionalItems",
}

var schemaListKeywords = []string{"allOf", "anyOf", "oneOf", "prefixItems"}

func normalizeSchema(node any) {
	schema, ok := node.(map[string]any)
	if !ok {
		return
	}
	if types, ok := schema["type"].([]any); ok {
		var nonNull []string
		for _, value := range types {
			name, _ := value.(string)
			if name != "null" {
				nonNull = append(nonNull, name)
			}
		}
		if len(nonNull) == 1 {
			schema["type"] = nonNull[0]
		}
	}
	for _, keyword := range schemaKeywords {
		normalizeSchema(schema[keyword])
	}
	for _, keyword := range schemaListKeywords {
		if items, ok := schema[keyword].([]any); ok {
			for _, item := range items {
				normalizeSchema(item)
			}
		}
	}
	for _, keyword := range schemaMapKeywords {
		if items, ok := schema[keyword].(map[string]any); ok {
			for _, item := range items {
				normalizeSchema(item)
			}
		}
	}
}

func (s *inputSchema) validateJSON(raw json.RawMessage) error {
	if s.resolved == nil {
		return nil
	}
	var instance any
	if err := json.Unmarshal(raw, &instance); err != nil {
		return err
	}
	return s.resolved.Validate(instance)
}

// Missing tool arguments validate as an empty object. RPC nulls stay null.
func decodeInput[In any](schema *inputSchema, raw json.RawMessage) (In, error) {
	var input In
	if !jsonrpc.HasValue(raw) {
		if reflect.TypeFor[In]() == anyMapType {
			return any(map[string]any{}).(In), nil
		}
		return input, schema.validateJSON(json.RawMessage("{}"))
	}
	if err := schema.validateJSON(raw); err != nil {
		return input, err
	}
	err := json.Unmarshal(raw, &input)
	return input, err
}

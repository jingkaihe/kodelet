package conversations

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"io"

	"github.com/pkg/errors"
)

// EachJSONArrayItem calls fn with the exact bytes of each array element, in order.
// Items are valid only during the call. Empty input and null are empty arrays.
func EachJSONArrayItem(raw json.RawMessage, fn func(index int, item json.RawMessage) error) error {
	if len(raw) == 0 {
		return nil
	}
	// Accept what encoding/json accepted when the history was written.
	decoder := jsontext.NewDecoder(bytes.NewBuffer(raw),
		jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true))
	start, err := decoder.ReadToken()
	if err != nil {
		return errors.Wrap(err, "invalid JSON array")
	}
	switch start.Kind() {
	case 'n':
	case '[':
		for index := 0; decoder.PeekKind() != ']'; index++ {
			item, err := decoder.ReadValue()
			if err != nil {
				return errors.Wrap(err, "invalid JSON array")
			}
			if err := fn(index, item); err != nil {
				return err
			}
		}
		if _, err := decoder.ReadToken(); err != nil {
			return errors.Wrap(err, "invalid JSON array")
		}
	default:
		return errors.New("JSON value is not an array")
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON array: unexpected data after the array")
	}
	return nil
}

// IsJSONArray reports whether EachJSONArrayItem accepts raw.
func IsJSONArray(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	if !json.Valid(raw) {
		return false
	}
	trimmed := bytes.TrimLeft(raw, " \t\r\n")
	return trimmed[0] == '[' || bytes.HasPrefix(trimmed, []byte("null"))
}

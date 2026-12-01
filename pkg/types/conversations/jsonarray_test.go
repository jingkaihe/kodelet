package conversations

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var jsonArraySeeds = []string{
	`[]`,
	` [ ] `,
	`null`,
	`[1,"two",null,true,{"a":[1,2]},[[]]]`,
	`[{"role":"user","content":"brackets ] } [ { and , commas"}]`,
	`[{"text":"quote \" and backslash \\ then ] end"},"\\"]`,
	`[ {"a" : 1} ,	"x" ,
	[ 2 , 3 ] ]`,
	`["日本語","emoji 😀","\u003c\u003e"]`,
	`[-1.5e10,0,"",{}]`,
	"[\"invalid utf-8 \xff\",{\"dup\":1,\"dup\":2}]",
}

func collectJSONArray(raw json.RawMessage) ([]json.RawMessage, error) {
	var items []json.RawMessage
	err := EachJSONArrayItem(raw, func(_ int, item json.RawMessage) error {
		items = append(items, append(json.RawMessage(nil), item...))
		return nil
	})
	return items, err
}

func TestEachJSONArrayItem(t *testing.T) {
	for _, input := range jsonArraySeeds {
		items, err := collectJSONArray(json.RawMessage(input))
		require.NoError(t, err, input)
		var want []json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(input), &want), input)
		require.Len(t, items, len(want), input)
		for i := range want {
			assert.Equal(t, string(want[i]), string(items[i]), input)
		}
	}

	items, err := collectJSONArray(nil)
	require.NoError(t, err)
	assert.Empty(t, items)
	for _, invalid := range []string{`{"a":1}`, `"text"`, `[1,`, `nope`, "[]\v", `  `, `[] []`} {
		_, err := collectJSONArray(json.RawMessage(invalid))
		assert.Error(t, err, invalid)
	}

	stop := errors.New("stop")
	calls := 0
	err = EachJSONArrayItem(json.RawMessage(`[1,2,3]`), func(int, json.RawMessage) error {
		calls++
		return stop
	})
	assert.ErrorIs(t, err, stop)
	assert.Equal(t, 1, calls)
}

func FuzzEachJSONArrayItem(f *testing.F) {
	for _, seed := range jsonArraySeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if input == "" {
			return
		}
		items, err := collectJSONArray(json.RawMessage(input))
		var want []json.RawMessage
		if json.Unmarshal([]byte(input), &want) != nil {
			assert.Error(t, err)
			assert.False(t, IsJSONArray(json.RawMessage(input)))
			return
		}
		require.NoError(t, err)
		assert.True(t, IsJSONArray(json.RawMessage(input)))
		require.Len(t, items, len(want))
		for i := range want {
			assert.Equal(t, string(want[i]), string(items[i]))
		}
	})
}

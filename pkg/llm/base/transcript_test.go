package base

import (
	"testing"

	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
)

func TestTranscriptPreservesOriginalOutputAlongsideStructuredResults(t *testing.T) {
	results := map[string]tooltypes.StructuredToolResult{
		"saved":   {ToolName: "bash", Success: true},
		"invalid": {ToolName: "bash", Data: make(chan int)},
	}
	entries := ToConversationEntries([]StreamableMessage{
		ToolResultMessage("saved", "", "original", results),
		ToolResultMessage("invalid", "", "fallback", results),
		ToolResultMessage("missing", "custom", "plain", results),
	})
	assert.Contains(t, entries[0].Content, `"success":true`)
	assert.Equal(t, "original", entries[0].ToolOutput)
	assert.Equal(t, "bash", entries[1].ToolName)
	assert.Equal(t, "fallback", entries[1].Content)
	assert.Equal(t, "custom", entries[2].ToolName)
	assert.Equal(t, "plain", entries[2].Content)
}

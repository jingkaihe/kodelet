package pageerrors

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReportsAreGroupedForTheCurrentVersion(t *testing.T) {
	var log Log
	assert.Empty(t, log.List("board", "3"))
	log.Add("board", "3", "draw is not defined")
	log.Add("board", "3", " draw is not defined ")
	log.Add("board", "3", "")
	require.Len(t, log.List("board", "3"), 1)
	assert.Equal(t, 2, log.List("board", "3")[0].Count)
	for i := range 25 {
		log.Add("board", "3", fmt.Sprintf("error %d", i))
	}
	assert.Len(t, log.List("board", "3"), maxReports)
	assert.Empty(t, log.List("board", "4"))
	assert.Empty(t, log.List("other", "3"))
	log.Add("board", "4", strings.Repeat("é", maxMessageLength))
	require.Len(t, log.List("board", "4"), 1)
	assert.LessOrEqual(t, len(log.List("board", "4")[0].Message), maxMessageLength)
	assert.Empty(t, log.List("board", "3"))
}

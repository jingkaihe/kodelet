package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentExecutorStartsKodeletWithTheRunEnvironment(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "invocations")
	kodelet := filepath.Join(dir, "kodelet")
	require.NoError(t, os.WriteFile(kodelet, []byte(`#!/bin/sh
echo "$* | $SCHEDULE_PROOF" >> "$INVOCATION_LOG"
exit 1
`), 0o755))
	env := runEnvironment{
		Kodelet: kodelet,
		Vars:    map[string]string{"SCHEDULE_PROOF": "from the login shell", "INVOCATION_LOG": log},
	}
	runs := agentExecutor{env: func() runEnvironment { return env }}

	_, err := runs.Execute(t.Context(), Schedule{Workspace: "runner-1", CWD: dir}, func(string) error { return nil }, nil)
	require.Error(t, err)
	_, err = runs.Status(t.Context(), "conversation-1")
	require.Error(t, err)
	require.Error(t, runs.Stop(t.Context(), "conversation-1", "turn-1"))

	data, err := os.ReadFile(log)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 3, "runs, status checks, and stops all start kodelet")
	assert.True(t, strings.HasPrefix(lines[0], "acp --runner runner-1"), lines[0])
	for _, line := range lines {
		assert.True(t, strings.HasSuffix(line, "| from the login shell"), line)
	}
}

func TestAgentExecutorReportsAMissingKodelet(t *testing.T) {
	runs := agentExecutor{env: func() runEnvironment {
		return runEnvironment{KodeletError: "kodelet executable \"kodelet\" not found on PATH; set kodelet in the schedule config"}
	}}
	_, err := runs.Execute(t.Context(), Schedule{}, func(string) error { return nil }, nil)
	assert.EqualError(t, err, "kodelet executable \"kodelet\" not found on PATH; set kodelet in the schedule config")

	runs = agentExecutor{env: func() runEnvironment { return runEnvironment{} }}
	_, err = runs.Status(t.Context(), "conversation-1")
	assert.EqualError(t, err, "the environment of kodelet processes is not resolved yet")
}

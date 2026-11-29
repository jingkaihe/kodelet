package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalServerServiceDefinitions(t *testing.T) {
	spec := localServerServiceSpec{
		Command: []string{"/opt/my tools/kodelet", "serve", "--service"},
		Env:     map[string]string{"KODELET_BASE_PATH": "/state/100%&co"},
		LogPath: "/state/server/server.log",
	}
	var plist bytes.Buffer
	require.NoError(t, launchdPlist.Execute(&plist, struct {
		Label string
		Spec  localServerServiceSpec
	}{"dev.kodelet.server", spec}))
	for _, expected := range []string{
		"<string>/opt/my tools/kodelet</string>\n    <string>serve</string>\n    <string>--service</string>",
		"<key>KODELET_BASE_PATH</key>\n    <string>/state/100%&amp;co</string>",
		"<key>KeepAlive</key>\n  <dict>\n    <key>SuccessfulExit</key>\n    <false/>",
		"<key>StandardOutPath</key>\n  <string>/state/server/server.log</string>",
	} {
		assert.Contains(t, plist.String(), expected)
	}

	var unit bytes.Buffer
	require.NoError(t, systemdUnit.Execute(&unit, spec))
	for _, expected := range []string{
		`ExecStart="/opt/my tools/kodelet" "serve" "--service"`,
		`Environment="KODELET_BASE_PATH=/state/100%%&co"`,
		"Restart=on-failure\n",
		"StandardOutput=append:/state/server/server.log\n",
	} {
		assert.Contains(t, unit.String(), expected)
	}
}

func TestLoginShellEnvironment(t *testing.T) {
	home := t.TempDir()
	profile := "echo rc output\nexport KODELET_TEST_LOGIN='two\nlines'\nexport KODELET_BASE_PATH=/elsewhere\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, ".profile"), []byte(profile), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	// dash keeps an inherited $_ exported and sets it to each command's last argument.
	t.Setenv("_", "/usr/bin/go")

	shell, login, err := readLoginShellEnvironment(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "/bin/sh", shell)
	merged := mergeLoginShellEnvironment([]string{"PATH=/usr/bin", "KODELET_BASE_PATH=/state"}, login)
	assert.Contains(t, merged, "KODELET_TEST_LOGIN=two\nlines")
	assert.Contains(t, merged, "KODELET_BASE_PATH=/state", "the service definition locates the server's state")
	for _, entry := range merged {
		assert.NotRegexp(t, `^(PWD|SHLVL|TERM)=`, entry, "shell session variables are dropped")
	}
}

type fakeLocalServerService struct {
	localServerService
	definition string
	start      func() error
}

func (s *fakeLocalServerService) Describe() string              { return "fake service" }
func (s *fakeLocalServerService) DefinitionPath() string        { return s.definition }
func (s *fakeLocalServerService) Start(_ context.Context) error { return s.start() }

func TestEnsureLocalServerStartsInstalledService(t *testing.T) {
	directory := localServerTestState(t)
	forbidLocalServerSpawn(t)
	require.NoError(t, os.MkdirAll(directory, 0o700))
	log := filepath.Join(directory, "server.log")
	require.NoError(t, os.WriteFile(log, []byte("Error: an earlier failure\n"), 0o600))
	starts := 0
	service := &fakeLocalServerService{definition: log, start: func() error {
		starts++
		file, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o600)
		require.NoError(t, err)
		defer file.Close()
		_, err = io.WriteString(file, "Error: port 1428 on localhost is already in use\n")
		return err
	}}
	previous := newLocalServerService
	newLocalServerService = func() (localServerService, error) { return service, nil }
	t.Cleanup(func() { newLocalServerService = previous })

	_, err := ensureLocalServer(t.Context(), io.Discard)
	require.EqualError(t, err, "the fake service failed to start: port 1428 on localhost is already in use; see "+log)
	assert.Equal(t, 1, starts)
}

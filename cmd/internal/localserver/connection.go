// Package localserver reads and verifies a local Kodelet server's connection details.
package localserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/controlplane"
	"github.com/jingkaihe/kodelet/pkg/runner/controlplaneurl"
	"github.com/pkg/errors"
)

type Connection struct {
	SchemaVersion int    `json:"schemaVersion"`
	URL           string `json:"url"`
	WebURL        string `json:"webUrl,omitempty"` // Browser sign-in URL; never append the local API credential.
	PID           int    `json:"pid"`
	InstanceID    string `json:"instanceId"`
	Version       string `json:"version"`
	ConfigFile    string `json:"configFile,omitempty"`
	ConfigMode    string `json:"configMode"`
	Managed       bool   `json:"managed"`
	// AuthDisabled servers publish no client-token; clients send no credential.
	AuthDisabled bool `json:"authDisabled,omitempty"`
}

type Status struct {
	APIReady       bool                              `json:"apiReady"`
	InstanceID     string                            `json:"instanceId"`
	Version        string                            `json:"version"`
	ActiveRuns     int                               `json:"activeRuns"`
	EmbeddedRunner controlplane.EmbeddedRunnerStatus `json:"embeddedRunner"`
}

func ReadConnection(directory string) (Connection, error) {
	var connection Connection
	data, err := os.ReadFile(filepath.Join(directory, "connection.json"))
	if err != nil {
		return connection, err
	}
	if err := json.Unmarshal(data, &connection); err != nil {
		return connection, errors.Wrap(err, "invalid local server connection state")
	}
	parsed, err := url.Parse(connection.URL)
	if err != nil || parsed.Scheme != "http" || !controlplaneurl.IsLoopbackHostname(parsed.Hostname()) || parsed.Port() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
		return connection, errors.New("invalid local server endpoint; expected a loopback HTTP address")
	}
	if connection.SchemaVersion != 1 || connection.InstanceID == "" {
		return connection, errors.New("unsupported local server connection state")
	}
	return connection, nil
}

// ReadToken returns no token for a server with authentication disabled.
func (connection Connection) ReadToken(directory string) (string, error) {
	if connection.AuthDisabled {
		return "", nil
	}
	token, err := os.ReadFile(filepath.Join(directory, "client-token"))
	return strings.TrimSpace(string(token)), err
}

func (connection Connection) Request(ctx context.Context, token, method, path string, body io.Reader) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, connection.URL+path, body)
	if err != nil {
		return nil, err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// Local discovery must not send its credential through an HTTP proxy.
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	return client.Do(request)
}

func (connection Connection) Probe(ctx context.Context, token string) (Status, error) {
	var status Status
	response, err := connection.Request(ctx, token, http.MethodGet, "/api/status", nil)
	if err != nil {
		return status, errors.Wrap(err, "could not contact the local server")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return status, errors.Errorf("local server status returned HTTP %d; check authentication and %s", response.StatusCode, connection.Logs())
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&status); err != nil {
		return status, errors.Wrap(err, "invalid local server status response")
	}
	if status.InstanceID != connection.InstanceID {
		return status, errors.New("local server instance does not match connection state; refusing to use a different server")
	}
	return status, nil
}

// Logs says where a server's logs are: a foreground 'kodelet serve'
// prints them instead of writing server.log.
func (connection Connection) Logs() string {
	if connection.Managed {
		return "'kodelet server logs'"
	}
	return fmt.Sprintf("the output of 'kodelet serve' (PID %d)", connection.PID)
}

func URLWithToken(baseURL string, authToken string) string {
	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		return baseURL
	}

	query := parsedURL.Query()
	query.Set("token", authToken)
	parsedURL.RawQuery = query.Encode()
	return parsedURL.String()
}

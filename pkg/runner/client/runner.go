package client

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/controlplaneurl"
	"github.com/jingkaihe/kodelet/pkg/runner/localstate"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	"github.com/jingkaihe/kodelet/pkg/version"
	pkgerrors "github.com/pkg/errors"
)

const (
	defaultReconnectMin         = time.Second
	defaultReconnectMax         = 30 * time.Second
	defaultManifestInterval     = 30 * time.Second
	defaultManifestProbeTimeout = 10 * time.Second
	connectionShutdownPeriod    = 5 * time.Second
)

// RunnerConfig configures one long-running workspace-bound runner process.
type RunnerConfig struct {
	Server               string
	AuthToken            string
	Workspace            string
	DisplayName          string
	ServiceOptions       ServiceOptions
	Store                *localstate.Store
	ReconnectMin         time.Duration
	ReconnectMax         time.Duration
	ManifestInterval     time.Duration
	ManifestProbeTimeout time.Duration
	OnRegistered         func(protocol.RegisterResult)
	OnRetry              func(error, time.Duration)
}

// Runner maintains one workspace lock, stable identity, and reconnecting control connection.
type Runner struct {
	config       RunnerConfig
	store        *localstate.Store
	workspace    string
	server       string
	websocketURL string
	credential   *localstate.Credential
	host         protocol.Host
	lockMu       sync.Mutex
	lock         *localstate.WorkspaceLock
	service      *Service
}

// NewRunner validates configuration and acquires no external resources.
func NewRunner(ctx context.Context, config RunnerConfig) (*Runner, error) {
	server, websocketURL, err := normalizeServerURL(config.Server)
	if err != nil {
		return nil, err
	}
	workspace, err := localstate.CanonicalWorkspace(config.Workspace)
	if err != nil {
		return nil, err
	}
	store := config.Store
	if store == nil {
		store, err = localstate.NewStore()
		if err != nil {
			return nil, err
		}
	}
	var credential *localstate.Credential
	if strings.TrimSpace(config.AuthToken) == "" {
		storedCredential, found, err := store.LoadCredential(server, workspace)
		if err != nil {
			return nil, pkgerrors.Wrap(err, "failed to load enrolled runner credential; re-enroll this runner with `kodelet runner enroll --replace`")
		}
		if found {
			credential = &storedCredential
		}
	}
	identity, err := store.LoadOrCreateHostIdentity()
	if err != nil {
		return nil, err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return nil, pkgerrors.Wrap(err, "failed to determine runner hostname")
	}
	if config.ReconnectMin <= 0 {
		config.ReconnectMin = defaultReconnectMin
	}
	if config.ReconnectMax <= 0 {
		config.ReconnectMax = defaultReconnectMax
	}
	if config.ReconnectMax < config.ReconnectMin {
		return nil, pkgerrors.New("runner reconnect maximum must not be shorter than its minimum")
	}
	if config.ManifestInterval <= 0 {
		config.ManifestInterval = defaultManifestInterval
	}
	if config.ManifestProbeTimeout <= 0 {
		config.ManifestProbeTimeout = defaultManifestProbeTimeout
	}
	config.Server = server
	config.Workspace = workspace
	config.DisplayName = strings.TrimSpace(config.DisplayName)
	host := protocol.Host{
		InstanceID: identity.InstanceID,
		Hostname:   hostname,
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		PID:        os.Getpid(),
	}
	serviceCtx := withRunnerLogFields(ctx, server, workspace, config.DisplayName, host)
	config.ServiceOptions.ArtifactBaseURL = server
	service, err := NewService(serviceCtx, workspace, config.ServiceOptions)
	if err != nil {
		return nil, err
	}
	return &Runner{
		config:       config,
		store:        store,
		workspace:    workspace,
		server:       server,
		websocketURL: websocketURL,
		credential:   credential,
		host:         host,
		service:      service,
	}, nil
}

// Commands discovers workspace and extension slash commands for an optional environment profile.
func (r *Runner) Commands(ctx context.Context, environmentProfile string) ([]slashcommands.Command, error) {
	if r == nil || r.service == nil {
		return nil, pkgerrors.New("runner is not initialized")
	}
	manifest, err := r.service.ProbeManifest(ctx, environmentProfile)
	if err != nil {
		return nil, err
	}
	return slices.Clone(manifest.Commands), nil
}

// AcquireWorkspaceLock claims this host workspace before it is registered.
func (r *Runner) AcquireWorkspaceLock() error {
	if r == nil || r.service == nil {
		return pkgerrors.New("runner is not initialized")
	}
	r.lockMu.Lock()
	defer r.lockMu.Unlock()
	if r.lock != nil {
		return nil
	}
	lock, err := r.store.AcquireWorkspaceLock(r.workspace, localstate.LockMetadata{
		PID:         r.host.PID,
		Hostname:    r.host.Hostname,
		Workspace:   r.workspace,
		Server:      r.server,
		DisplayName: r.config.DisplayName,
		StartedAt:   time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	r.lock = lock
	return nil
}

// Run acquires the workspace lock and keeps the runner connected until cancellation.
func (r *Runner) Run(ctx context.Context) (runErr error) {
	if r == nil || r.service == nil {
		return pkgerrors.New("runner is not initialized")
	}
	ctx = r.loggingContext(ctx)
	startedAt := time.Now()
	logger.G(ctx).Info("starting workspace runner")
	defer func() {
		log := logger.G(r.loggingContext(ctx)).WithField("duration", time.Since(startedAt))
		if runErr != nil {
			log.WithError(runErr).Error("workspace runner stopped with error")
			return
		}
		log.Info("workspace runner stopped")
	}()

	if err := r.AcquireWorkspaceLock(); err != nil {
		return err
	}
	defer func() {
		if err := r.Close(); err != nil {
			logger.G(r.loggingContext(ctx)).WithError(err).Warn("failed to close runner")
		}
	}()

	// A service host can provision enrollment after construction, while holding
	// the workspace lock. Pin that credential before starting the transport.
	if strings.TrimSpace(r.config.AuthToken) == "" {
		credential, found, err := r.store.LoadCredential(r.server, r.workspace)
		if err != nil {
			return pkgerrors.Wrap(err, "failed to load enrolled runner credential")
		}
		r.credential = nil
		if found {
			r.credential = &credential
		}
	}

	backoff := r.config.ReconnectMin
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		connected, err := r.runConnection(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if connected {
			backoff = r.config.ReconnectMin
		}
		if isPermanentConnectionError(err) {
			return err
		}
		retryCtx := r.loggingContext(ctx)
		if connected {
			retryCtx = r.registrationLoggingContext(retryCtx)
		}
		logger.G(retryCtx).
			WithError(err).
			WithField("retry_in", backoff).
			WithField("connection_registered", connected).
			Warn("runner connection lost; retrying")
		if r.config.OnRetry != nil {
			r.config.OnRetry(err, backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff = min(backoff*2, r.config.ReconnectMax)
	}
}

// Close releases runner-owned local resources. It must not race with Run.
func (r *Runner) Close() error {
	if r == nil {
		return nil
	}
	r.lockMu.Lock()
	defer r.lockMu.Unlock()
	lock := r.lock
	serviceErr := r.service.Close()
	if lock == nil {
		return serviceErr
	}
	lockErr := lock.Close()
	if lockErr == nil && r.lock == lock {
		r.lock = nil
	}
	if serviceErr != nil {
		if lockErr != nil {
			return pkgerrors.Wrapf(serviceErr, "workspace lock release also failed: %v", lockErr)
		}
		return serviceErr
	}
	return lockErr
}

func (r *Runner) runConnection(ctx context.Context) (bool, error) {
	ctx = r.loggingContext(ctx)
	logger.G(ctx).Debug("connecting runner to server")
	if _, err := r.refreshStoredCredential(); err != nil {
		return false, &permanentConnectionError{err: pkgerrors.Wrap(err, "failed to reload enrolled runner credential")}
	}
	headers, keyAuthenticated, err := r.connectionHeaders()
	if err != nil {
		return false, err
	}
	dialer := websocket.Dialer{Subprotocols: []string{protocol.Subprotocol}}
	conn, response, err := dialer.DialContext(ctx, r.websocketURL, headers)
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}
	if err != nil {
		if response != nil && (response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden) {
			if keyAuthenticated {
				changed, reloadErr := r.refreshStoredCredential()
				if reloadErr != nil {
					return false, &permanentConnectionError{err: pkgerrors.Wrap(reloadErr, "failed to reload rejected runner credential")}
				}
				if changed {
					return false, pkgerrors.New("runner credential was replaced; reconnecting with the new credential")
				}
				pending, found, pendingErr := r.store.LoadPendingEnrollment(r.server, r.workspace)
				if pendingErr != nil {
					return false, &permanentConnectionError{err: pkgerrors.Wrap(pendingErr, "failed to inspect pending runner credential replacement")}
				}
				if found && pending.ExpiresAt.After(time.Now()) {
					return false, pkgerrors.New("runner credential replacement is awaiting local delivery; retrying")
				}
				return false, &permanentConnectionError{err: pkgerrors.Errorf("runner credential authentication failed with HTTP %d; the credential may be unknown or revoked, so re-enroll this runner", response.StatusCode)}
			}
			return false, &permanentConnectionError{err: pkgerrors.Errorf("runner authentication failed with HTTP %d", response.StatusCode)}
		}
		return false, pkgerrors.Wrap(err, "failed to connect runner websocket")
	}
	if conn.Subprotocol() != protocol.Subprotocol {
		_ = conn.Close()
		return false, &permanentConnectionError{err: pkgerrors.New("server did not negotiate the runner websocket subprotocol")}
	}

	peer, err := protocol.NewPeer(conn, protocol.PeerConfig{
		RequestPrefix:               "runner",
		Handler:                     r.service,
		Notifications:               r.service,
		MaxConcurrentWorkspaceCalls: workspaceRPCProcesses * (1 + workspaceRPCQueue),
	})
	if err != nil {
		_ = conn.Close()
		return false, err
	}
	r.service.Attach(peer)
	if err := peer.Start(ctx); err != nil {
		_ = peer.Close()
		return false, err
	}
	defer func() {
		_ = peer.Close()
		if abortErr := r.service.AbortActiveRun(context.WithoutCancel(ctx)); abortErr != nil {
			logger.G(ctx).WithError(abortErr).Warn("failed to abort runner environment after disconnect")
		}
	}()

	cached, found, err := r.store.LoadRegistration(r.server, r.workspace)
	if err != nil {
		return false, err
	}
	params := protocol.RegisterParams{
		ProtocolVersions: []int{protocol.Version},
		Capabilities: protocol.RunnerCapabilities{
			Reload:                  true,
			SessionExtensions:       true,
			WorkspaceGitDiff:        true,
			WorkspaceGitCommit:      true,
			WorkspaceTerminal:       true,
			WorkspaceSessionCleanup: true,
			WorkspaceBrowser:        r.service.browserManager.Enabled(),
			WorkspaceDiscovery:      true,
			WorkspaceInspection:     true,
			WorkspaceMessageHistory: true,
			WorkspaceCWD:            true,
			WorkspaceInventory:      true,
			WorkspaceRPC:            r.service.supportsWorkspaceRPC(),
			WorkspaceRPCWorkers:     r.service.supportsWorkspaceRPC(),
			RunCheckpoint:           true,
			Projects:                true,
		},
		DisplayName: r.config.DisplayName,
		Host:        r.host,
		Workspace: protocol.Workspace{
			Path: r.workspace,
			Name: filepath.Base(r.workspace),
		},
		KodeletVersion: version.Get().Version,
	}
	if found {
		params.RunnerID = cached.RunnerID
	}
	registration, err := registerRunner(ctx, peer, params, !keyAuthenticated)
	if err != nil {
		return false, err
	}
	if err := r.service.SetRegistration(registration); err != nil {
		return false, err
	}
	connected := true
	if err := r.store.SaveRegistration(localstate.Registration{
		Server:      r.server,
		Workspace:   r.workspace,
		RunnerID:    registration.RunnerID,
		DisplayName: r.config.DisplayName,
	}); err != nil {
		return connected, err
	}
	metadata := r.lock.Metadata()
	metadata.RunnerID = registration.RunnerID
	if err := r.lock.WriteMetadata(metadata); err != nil {
		return connected, err
	}

	heartbeatInterval := time.Duration(registration.HeartbeatIntervalMS) * time.Millisecond
	if heartbeatInterval <= 0 {
		heartbeatInterval = 15 * time.Second
	}
	ctx = withRunnerRegistrationLogFields(ctx, registration)
	connectionCtx, cancelConnection := context.WithCancel(ctx)
	defer cancelConnection()
	go func() {
		select {
		case <-peer.TransportDone():
			cancelConnection()
		case <-connectionCtx.Done():
		}
	}()

	// Cold discovery needs negotiated capabilities and may exceed the refresh timeout.
	initialDigest, err := r.service.ProbeManifestDigest(connectionCtx)
	if err != nil {
		err = pkgerrors.Wrap(err, "failed to discover initial runner manifest")
		if connectionCtx.Err() == nil && peer.Err() == nil {
			return connected, &permanentConnectionError{err: err}
		}
		return connected, err
	}
	logger.G(ctx).WithFields(map[string]any{
		"heartbeat_interval": heartbeatInterval,
		"manifest_digest":    initialDigest,
	}).Info("runner registered with server")
	if r.config.OnRegistered != nil {
		r.config.OnRegistered(registration)
	}
	if err := r.sendHeartbeat(ctx, peer, registration); err != nil {
		return connected, err
	}
	heartbeatTicker := time.NewTicker(heartbeatInterval)
	manifestTicker := time.NewTicker(r.config.ManifestInterval)
	defer heartbeatTicker.Stop()
	defer manifestTicker.Stop()
	lastAdvertisedDigest := initialDigest
	type manifestProbeResult struct {
		digest string
		err    error
	}
	probeResults := make(chan manifestProbeResult, 1)
	probeInFlight := false

	for {
		select {
		case <-ctx.Done():
			logger.G(ctx).Debug("disconnecting runner from server")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), connectionShutdownPeriod)
			_ = peer.Notify(shutdownCtx, protocol.MethodRunnerGoodbye, protocol.GoodbyeParams{
				RunnerID:   registration.RunnerID,
				Generation: registration.Generation,
				Reason:     "runner process stopped",
			})
			_ = peer.Shutdown(shutdownCtx, websocket.CloseNormalClosure, "runner process stopped")
			cancel()
			return connected, nil
		case <-peer.TransportDone():
			return connected, peer.Err()
		case <-heartbeatTicker.C:
			if err := r.sendHeartbeat(ctx, peer, registration); err != nil {
				return connected, err
			}
		case <-manifestTicker.C:
			if probeInFlight {
				continue
			}
			probeInFlight = true
			go func() {
				digest, probeErr := r.probeManifestDigest(connectionCtx)
				select {
				case probeResults <- manifestProbeResult{digest: digest, err: probeErr}:
				case <-connectionCtx.Done():
				}
			}()
		case result := <-probeResults:
			probeInFlight = false
			if result.err != nil {
				logger.G(ctx).WithError(result.err).Warn("failed to refresh runner manifest digest")
				continue
			}
			if result.digest != lastAdvertisedDigest {
				if err := peer.Notify(ctx, protocol.MethodRunnerManifestChanged, protocol.ManifestChangedParams{
					RunnerID:       registration.RunnerID,
					Generation:     registration.Generation,
					ManifestDigest: result.digest,
				}); err != nil {
					return connected, err
				}
				logger.G(ctx).WithFields(map[string]any{
					"previous_manifest_digest": lastAdvertisedDigest,
					"manifest_digest":          result.digest,
				}).Info("runner manifest changed")
				lastAdvertisedDigest = result.digest
			}
		}
	}
}

func (r *Runner) loggingContext(ctx context.Context) context.Context {
	if r == nil {
		if ctx == nil {
			return context.Background()
		}
		return ctx
	}
	return withRunnerLogFields(ctx, r.server, r.workspace, r.config.DisplayName, r.host)
}

func (r *Runner) registrationLoggingContext(ctx context.Context) context.Context {
	ctx = r.loggingContext(ctx)
	if r.service == nil {
		return ctx
	}
	r.service.mu.Lock()
	registration := protocol.RegisterResult{
		RunnerID:   r.service.runnerID,
		Generation: r.service.generation,
	}
	r.service.mu.Unlock()
	if strings.TrimSpace(registration.RunnerID) == "" || registration.Generation <= 0 {
		return ctx
	}
	return withRunnerRegistrationLogFields(ctx, registration)
}

func withRunnerLogFields(ctx context.Context, server, workspace, displayName string, host protocol.Host) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	log := logger.G(ctx).WithFields(map[string]any{
		"server":           server,
		"workspace":        workspace,
		"host_instance_id": host.InstanceID,
		"hostname":         host.Hostname,
		"pid":              host.PID,
	})
	if displayName = strings.TrimSpace(displayName); displayName != "" {
		log = log.WithField("display_name", displayName)
	}
	return logger.WithLogger(ctx, log)
}

func withRunnerRegistrationLogFields(ctx context.Context, registration protocol.RegisterResult) context.Context {
	return logger.WithLogger(ctx, logger.G(ctx).WithFields(map[string]any{
		"runner_id":  strings.TrimSpace(registration.RunnerID),
		"generation": registration.Generation,
	}))
}

func (r *Runner) connectionHeaders() (http.Header, bool, error) {
	headers := http.Header{}
	if token := strings.TrimSpace(r.config.AuthToken); token != "" {
		headers.Set("Authorization", "Bearer "+token)
		return headers, false, nil
	}
	if r.credential == nil {
		return headers, false, nil
	}

	proof, err := protocol.SignDPoPProof(r.credential.PrivateKey, protocol.DPoPProofOptions{
		Method:      http.MethodGet,
		TargetURL:   r.websocketURL,
		AccessToken: r.credential.AccessToken,
	})
	if err != nil {
		return nil, true, &permanentConnectionError{err: pkgerrors.Wrap(err, "stored runner credential cannot sign a DPoP proof; re-enroll this runner")}
	}
	headers.Set("Authorization", protocol.DPoPAuthorizationScheme+" "+r.credential.AccessToken)
	headers.Set(protocol.DPoPHeader, proof)
	return headers, true, nil
}

func (r *Runner) refreshStoredCredential() (bool, error) {
	if r == nil || strings.TrimSpace(r.config.AuthToken) != "" {
		return false, nil
	}
	stored, found, err := r.store.LoadCredential(r.server, r.workspace)
	if err != nil {
		return false, err
	}
	if !found {
		changed := r.credential != nil
		r.credential = nil
		return changed, nil
	}
	changed := r.credential == nil || r.credential.CredentialID != stored.CredentialID || r.credential.AccessToken != stored.AccessToken
	r.credential = &stored
	return changed, nil
}

func (r *Runner) probeManifestDigest(ctx context.Context) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, r.config.ManifestProbeTimeout)
	defer cancel()
	return r.service.ProbeManifestDigest(probeCtx)
}

func (r *Runner) sendHeartbeat(ctx context.Context, peer *protocol.Peer, registration protocol.RegisterResult) error {
	state, activeRunIDs, manifestDigest := r.service.HeartbeatSnapshotRuns()
	activeRunID := ""
	if len(activeRunIDs) == 1 {
		activeRunID = activeRunIDs[0]
	}
	return peer.Notify(ctx, protocol.MethodRunnerHeartbeat, protocol.HeartbeatParams{
		RunnerID:       registration.RunnerID,
		Generation:     registration.Generation,
		State:          state,
		ActiveRunID:    activeRunID,
		ActiveRunIDs:   activeRunIDs,
		ManifestDigest: manifestDigest,
	})
}

func registerRunner(ctx context.Context, peer *protocol.Peer, params protocol.RegisterParams, allowStaleRunnerIDFallback bool) (protocol.RegisterResult, error) {
	var result protocol.RegisterResult
	err := peer.Call(ctx, protocol.MethodRunnerRegister, params, &result)
	if err == nil {
		return result, nil
	}
	var rpcErr *protocol.RPCError
	if !allowStaleRunnerIDFallback || params.RunnerID == "" || !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrorCodeStale || (rpcErr.Reason() != "" && rpcErr.Reason() != protocol.ErrorReasonRunnerNotFound) {
		return protocol.RegisterResult{}, err
	}
	params.RunnerID = ""
	if err := peer.Call(ctx, protocol.MethodRunnerRegister, params, &result); err != nil {
		return protocol.RegisterResult{}, err
	}
	return result, nil
}

func normalizeServerURL(raw string) (string, string, error) {
	server, err := controlplaneurl.NormalizeBase(raw)
	if err != nil {
		return "", "", err
	}
	websocketURL, err := controlplaneurl.WebSocketEndpoint(server, "api", "runner", "v1", "connect")
	if err != nil {
		return "", "", err
	}
	return server, websocketURL, nil
}

func isLoopbackHostname(hostname string) bool {
	return controlplaneurl.IsLoopbackHostname(hostname)
}

type permanentConnectionError struct {
	err error
}

func (e *permanentConnectionError) Error() string { return e.err.Error() }
func (e *permanentConnectionError) Unwrap() error { return e.err }

func isPermanentConnectionError(err error) bool {
	var permanent *permanentConnectionError
	return errors.As(err, &permanent)
}

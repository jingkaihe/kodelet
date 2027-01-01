package registry

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	conversationsqlite "github.com/jingkaihe/kodelet/pkg/conversations/sqlite"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	conversationtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type fakeLink struct {
	mu       sync.Mutex
	call     func(context.Context, string, any, any) error
	closed   bool
	done     chan struct{}
	doneOnce sync.Once
	err      error
}

type testPersistence struct {
	state               PersistedState
	saveRunnerErr       error
	saveRunnerAndRunErr error
	saveRunnerCalls     int
}

type fakeCredentialAuthorizer struct {
	credentialActive       bool
	credentialErr          error
	host                   string
	workspace              string
	credentialID           string
	runnerID               string
	credentialRequestCount int
}

func (a *fakeCredentialAuthorizer) RunnerCredentialActive(_ context.Context, credentialID, runnerID, hostInstanceID, workspacePath string) (bool, error) {
	a.credentialRequestCount++
	a.credentialID = credentialID
	a.runnerID = runnerID
	a.host = hostInstanceID
	a.workspace = workspacePath
	return a.credentialActive, a.credentialErr
}

func (p *testPersistence) Load(context.Context) (PersistedState, error) {
	state := p.state
	state.Runners = append([]Runner(nil), state.Runners...)
	state.Runs = append([]Run(nil), state.Runs...)
	state.Affinities = make(map[string]ConversationAffinity, len(p.state.Affinities))
	for conversationID, affinity := range p.state.Affinities {
		state.Affinities[conversationID] = affinity
	}
	return state, nil
}

func (p *testPersistence) SaveRunner(_ context.Context, runner Runner) error {
	p.saveRunnerCalls++
	if p.saveRunnerErr != nil {
		return p.saveRunnerErr
	}
	p.upsertRunner(runner)
	return nil
}

func (p *testPersistence) SaveRun(_ context.Context, run Run) error {
	p.upsertRun(run)
	return nil
}

func (p *testPersistence) SaveRunnerAndRun(_ context.Context, runner Runner, run Run) error {
	return p.SaveRunnerAndRuns(context.Background(), runner, []Run{run})
}

func (p *testPersistence) SaveRunnerAndRuns(_ context.Context, runner Runner, runs []Run) error {
	if p.saveRunnerAndRunErr != nil {
		return p.saveRunnerAndRunErr
	}
	p.upsertRunner(runner)
	for _, run := range runs {
		p.upsertRun(run)
	}
	return nil
}

func (p *testPersistence) BindConversation(_ context.Context, conversationID, runnerID, environmentProfile string, _ time.Time) error {
	if p.state.Affinities == nil {
		p.state.Affinities = make(map[string]ConversationAffinity)
	}
	if existing, ok := p.state.Affinities[conversationID]; ok && (existing.RunnerID != runnerID || existing.EnvironmentProfile != environmentProfile) {
		return errors.New("conversation is already bound to another runner")
	}
	p.state.Affinities[conversationID] = ConversationAffinity{RunnerID: runnerID, EnvironmentProfile: environmentProfile}
	return nil
}

func (p *testPersistence) ConversationAffinity(_ context.Context, conversationID string) (ConversationAffinity, bool, error) {
	affinity, ok := p.state.Affinities[conversationID]
	return affinity, ok, nil
}

func (*testPersistence) RemoveRunner(context.Context, string, bool) (RemovalResult, error) {
	return RemovalResult{}, errors.New("not implemented")
}

func (*testPersistence) Close() error { return nil }

func (p *testPersistence) upsertRunner(runner Runner) {
	for i := range p.state.Runners {
		if p.state.Runners[i].ID == runner.ID {
			p.state.Runners[i] = runner
			return
		}
	}
	p.state.Runners = append(p.state.Runners, runner)
}

func (p *testPersistence) upsertRun(run Run) {
	for i := range p.state.Runs {
		if p.state.Runs[i].ID == run.ID {
			p.state.Runs[i] = run
			return
		}
	}
	p.state.Runs = append(p.state.Runs, run)
}

type fakeUIRequestRouter struct {
	identity UIRequestIdentity
	method   string
	params   json.RawMessage
}

func (r *fakeUIRequestRouter) HandleRunnerUIRequest(_ context.Context, identity UIRequestIdentity, method string, params json.RawMessage) (any, *protocol.RPCError) {
	r.identity = identity
	r.method = method
	r.params = append(json.RawMessage(nil), params...)
	return map[string]bool{"ok": true}, nil
}

func newFakeLink() *fakeLink {
	return &fakeLink{done: make(chan struct{})}
}

func (l *fakeLink) Call(ctx context.Context, method string, params any, result any) error {
	l.mu.Lock()
	call := l.call
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return protocol.ErrPeerClosed
	}
	if call != nil {
		return call(ctx, method, params, result)
	}
	return nil
}

func (l *fakeLink) CallTracked(ctx context.Context, method string, params any, result any, onRequestID func(string)) error {
	if onRequestID != nil {
		onRequestID("fake:request")
	}
	return l.Call(ctx, method, params, result)
}

func (l *fakeLink) Notify(context.Context, string, any) error { return nil }

func (l *fakeLink) Close() error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	l.doneOnce.Do(func() { close(l.done) })
	return nil
}

func (l *fakeLink) Done() <-chan struct{} { return l.done }
func (l *fakeLink) Err() error            { return l.err }

func (l *fakeLink) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

func TestRegisterUpsertsWorkspaceIdentityAndFencesStaleConnections(t *testing.T) {
	registry := newTestRegistry(t)
	firstLink := newFakeLink()
	params := testRegisterParams("host-one", "/work/project")

	first, err := registry.Register(params, firstLink)
	require.NoError(t, err)
	assert.Equal(t, int64(1), first.Generation)
	assert.True(t, first.RemoteProfiles)

	secondLink := newFakeLink()
	params.RunnerID = first.RunnerID
	params.DisplayName = "renamed"
	second, err := registry.Register(params, secondLink)
	require.NoError(t, err)
	assert.True(t, second.RemoteProfiles)
	assert.Equal(t, first.RunnerID, second.RunnerID)
	assert.Equal(t, int64(2), second.Generation)
	assert.True(t, firstLink.isClosed())

	registry.Detach(first.RunnerID, first.ConnectionID, first.Generation, context.Canceled)
	runner, ok := registry.Runner(first.RunnerID)
	require.True(t, ok)
	assert.True(t, runner.Connected)
	assert.Equal(t, second.ConnectionID, runner.ConnectionID)
	assert.Equal(t, "renamed", runner.DisplayName)

	params.Workspace.Path = "/work/other"
	_, err = registry.Register(params, newFakeLink())
	assert.ErrorContains(t, err, "another host workspace")
}

func TestCallRunnerRoutesWorkspaceMethodsAndFencesReconnects(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	params := testRegisterParams("host-workspace", "/work/workspace")
	params.Capabilities.WorkspaceGitDiff = true
	params.Capabilities.WorkspaceTerminal = true
	params.Capabilities.WorkspaceSessionCleanup = true
	params.Capabilities.WorkspaceRPC = true
	params.Capabilities.WorkspaceRPCWorkers = true
	registration, err := registry.Register(params, link)
	require.NoError(t, err)
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateIdle,
	}))

	link.call = func(_ context.Context, method string, params any, result any) error {
		assert.Equal(t, protocol.MethodWorkspaceGitDiff, method)
		assert.IsType(t, protocol.WorkspaceGitDiffParams{}, params)
		output := result.(*protocol.WorkspaceGitDiffResult)
		*output = protocol.WorkspaceGitDiffResult{CWD: "/work/workspace", Diff: "diff", HasDiff: true}
		return nil
	}
	var diff protocol.WorkspaceGitDiffResult
	require.NoError(t, registry.CallRunner(t.Context(), registration.RunnerID, registration.Generation, protocol.MethodWorkspaceGitDiff, protocol.WorkspaceGitDiffParams{}, &diff))
	assert.True(t, diff.HasDiff)
	runner, found := registry.Runner(registration.RunnerID)
	require.True(t, found)
	assert.True(t, runner.WorkspaceGitDiff)
	assert.True(t, runner.WorkspaceTerminal)
	assert.True(t, runner.WorkspaceSessionCleanup)
	assert.True(t, runner.WorkspaceRPC)
	assert.True(t, runner.WorkspaceRPCWorkers)
	require.NoError(t, registry.ValidateRunnerCall(registration.RunnerID, registration.Generation, protocol.MethodWorkspaceExtensionCall))
	require.NoError(t, registry.ValidateRunnerCall(registration.RunnerID, registration.Generation, protocol.MethodWorkspaceSessionsDiscard))
	require.NoError(t, registry.ValidateRunnerCall(registration.RunnerID, registration.Generation, protocol.MethodWorkspaceSessionsHeartbeat))
	link.call = func(_ context.Context, method string, params, _ any) error {
		assert.Equal(t, protocol.MethodWorkspaceTerminalClose, method)
		assert.Equal(t, protocol.WorkspaceTerminalCloseParams{ConversationID: "conversation", TerminalID: "tab-1"}, params)
		return nil
	}
	require.NoError(t, registry.CallRunner(t.Context(), registration.RunnerID, registration.Generation, protocol.MethodWorkspaceTerminalClose,
		protocol.WorkspaceTerminalCloseParams{ConversationID: "conversation", TerminalID: "tab-1"}, nil))

	started := make(chan struct{})
	release := make(chan struct{})
	link.call = func(context.Context, string, any, any) error {
		close(started)
		<-release
		return nil
	}
	callDone := make(chan error, 1)
	go func() {
		callDone <- registry.CallRunner(t.Context(), registration.RunnerID, registration.Generation, protocol.MethodWorkspaceTerminalOpen, protocol.WorkspaceTerminalOpenParams{ConversationID: "conversation"}, nil)
	}()
	<-started
	replacement := newFakeLink()
	params.RunnerID = registration.RunnerID
	params.Capabilities.WorkspaceSessionCleanup = false
	params.Capabilities.WorkspaceRPC = false
	params.Capabilities.WorkspaceRPCWorkers = false
	replacementRegistration, err := registry.Register(params, replacement)
	require.NoError(t, err)
	runner, found = registry.Runner(replacementRegistration.RunnerID)
	require.True(t, found)
	assert.False(t, runner.WorkspaceSessionCleanup)
	assert.False(t, runner.WorkspaceRPC)
	assert.False(t, runner.WorkspaceRPCWorkers)
	require.NoError(t, registry.Heartbeat(replacementRegistration.RunnerID, replacementRegistration.ConnectionID, replacementRegistration.Generation, protocol.HeartbeatParams{
		RunnerID:   replacementRegistration.RunnerID,
		Generation: replacementRegistration.Generation,
		State:      protocol.RunnerStateIdle,
	}))
	close(release)
	require.ErrorContains(t, <-callDone, "connection changed")
	require.ErrorIs(t, registry.ValidateRunnerCall(replacementRegistration.RunnerID, replacementRegistration.Generation, protocol.MethodWorkspaceExtensionCall), ErrRunnerCapabilityUnsupported)
	require.ErrorIs(t, registry.ValidateRunnerCall(replacementRegistration.RunnerID, replacementRegistration.Generation, protocol.MethodWorkspaceSessionsDiscard), ErrRunnerCapabilityUnsupported)
	require.ErrorIs(t, registry.ValidateRunnerCall(replacementRegistration.RunnerID, replacementRegistration.Generation, protocol.MethodWorkspaceSessionsHeartbeat), ErrRunnerCapabilityUnsupported)
	require.ErrorContains(t, registry.ValidateRunnerCall(replacementRegistration.RunnerID, registration.Generation, protocol.MethodWorkspaceTerminalOpen), "connection changed")

	registry.Detach(replacementRegistration.RunnerID, replacementRegistration.ConnectionID, replacementRegistration.Generation, nil)
	require.ErrorContains(t, registry.CallRunner(t.Context(), replacementRegistration.RunnerID, replacementRegistration.Generation, protocol.MethodWorkspaceGitDiff, protocol.WorkspaceGitDiffParams{}, nil), "offline")
}

func TestCallRunnerRejectsUnsupportedWorkspaceCapabilityBeforeRPC(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	called := false
	link.call = func(context.Context, string, any, any) error {
		called = true
		return nil
	}
	registration, err := registry.Register(testRegisterParams("host-no-workspace-tools", "/work/no-tools"), link)
	require.NoError(t, err)
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateIdle,
	}))

	err = registry.CallRunner(t.Context(), registration.RunnerID, registration.Generation, protocol.MethodWorkspaceGitDiff, protocol.WorkspaceGitDiffParams{}, nil)
	require.ErrorIs(t, err, ErrRunnerCapabilityUnsupported)
	err = registry.CallRunner(t.Context(), registration.RunnerID, registration.Generation, protocol.MethodWorkspaceTerminalClose, protocol.WorkspaceTerminalCloseParams{ConversationID: "conversation"}, nil)
	require.ErrorIs(t, err, ErrRunnerCapabilityUnsupported)
	assert.False(t, called)

	capableLink := newFakeLink()
	capableCalled := false
	capableLink.call = func(context.Context, string, any, any) error {
		capableCalled = true
		return nil
	}
	capableParams := testRegisterParams("host-workspace-tools", "/work/tools")
	capableParams.Capabilities.WorkspaceGitDiff = true
	capableParams.Capabilities.WorkspaceTerminal = true
	capableRegistration, err := registry.Register(capableParams, capableLink)
	require.NoError(t, err)
	require.NoError(t, registry.Heartbeat(capableRegistration.RunnerID, capableRegistration.ConnectionID, capableRegistration.Generation, protocol.HeartbeatParams{
		RunnerID:   capableRegistration.RunnerID,
		Generation: capableRegistration.Generation,
		State:      protocol.RunnerStateIdle,
	}))

	err = registry.CallRunner(t.Context(), capableRegistration.RunnerID, capableRegistration.Generation, "workspace.unknown", struct{}{}, nil)
	require.ErrorIs(t, err, ErrRunnerCapabilityUnsupported)
	assert.False(t, capableCalled)
}

func TestCallRunnerMessageHistoryCapability(t *testing.T) {
	registry := newTestRegistry(t)
	params := testRegisterParams("history-host", "/runner/workspace")
	params.Capabilities.WorkspaceInspection = true
	for _, supported := range []bool{false, true, false} {
		params.Capabilities.WorkspaceMessageHistory = supported
		link := newFakeLink()
		calls := 0
		link.call = func(_ context.Context, method string, params, result any) error {
			calls++
			assert.Equal(t, protocol.MethodWorkspaceMessageHistory, method)
			assert.Equal(t, protocol.WorkspaceMessageHistoryParams{CWD: "/runner/selected"}, params)
			*result.(*protocol.WorkspaceMessageHistoryResult) = protocol.WorkspaceMessageHistoryResult{CWD: "/runner/selected", ScopeCWD: "/runner/selected", Messages: []string{"stored message"}}
			return nil
		}
		registration, err := registry.Register(params, link)
		require.NoError(t, err)
		params.RunnerID = registration.RunnerID
		markRunnerReady(t, registry, registration)
		runner, found := registry.Runner(registration.RunnerID)
		require.True(t, found)
		assert.Equal(t, supported, runner.WorkspaceMessageHistory, "reconnection must refresh the capability")
		var result protocol.WorkspaceMessageHistoryResult
		err = registry.CallRunner(t.Context(), registration.RunnerID, registration.Generation, protocol.MethodWorkspaceMessageHistory, protocol.WorkspaceMessageHistoryParams{CWD: "/runner/selected"}, &result)
		if supported {
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
			assert.Equal(t, []string{"stored message"}, result.Messages)
		} else {
			require.ErrorIs(t, err, ErrRunnerCapabilityUnsupported)
			assert.Zero(t, calls, "inspection support alone must not authorize history RPCs")
		}
	}
}

func TestRegisterAuthenticatedBindsConnectionToEnrolledRunnerIdentity(t *testing.T) {
	registry := newTestRegistry(t)
	enrollment := testEnrollmentStartRequest(t, "host-enrolled", "/work/enrolled")
	offline, err := registry.EnsureOfflineRegistration(enrollment)
	require.NoError(t, err)

	params := testRegisterParams("host-enrolled", "/work/enrolled")
	registration, err := registry.RegisterAuthenticated(params, newFakeLink(), RegistrationPrincipal{
		Mode:           RegistrationAuthKey,
		CredentialID:   "credential-one",
		RunnerID:       offline.ID,
		HostInstanceID: "host-enrolled",
		WorkspacePath:  "/work/enrolled",
	})
	require.NoError(t, err)
	assert.Equal(t, offline.ID, registration.RunnerID)
	assert.True(t, registration.RemoteProfiles)

	params.RunnerID = "runner-other"
	_, err = registry.RegisterAuthenticated(params, newFakeLink(), RegistrationPrincipal{
		Mode:           RegistrationAuthKey,
		CredentialID:   "credential-one",
		RunnerID:       offline.ID,
		HostInstanceID: "host-enrolled",
		WorkspacePath:  "/work/enrolled",
	})
	require.ErrorContains(t, err, "runner id does not match")

	params.RunnerID = ""
	params.Workspace.Path = "/work/other"
	_, err = registry.RegisterAuthenticated(params, newFakeLink(), RegistrationPrincipal{
		Mode:           RegistrationAuthKey,
		CredentialID:   "credential-one",
		RunnerID:       offline.ID,
		HostInstanceID: "host-enrolled",
		WorkspacePath:  "/work/enrolled",
	})
	require.ErrorContains(t, err, "does not match its enrolled credential")

	_, err = registry.RegisterAuthenticated(testRegisterParams("host-enrolled", "/work/enrolled"), newFakeLink(), RegistrationPrincipal{Mode: RegistrationAuthKey})
	require.ErrorContains(t, err, "principal is incomplete")
}

func TestKeyRegistrationRevalidatesCredentialAndReplacementDisconnectsOldConnection(t *testing.T) {
	authorizer := &fakeCredentialAuthorizer{credentialActive: true}
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Credentials:       authorizer,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })

	offline, err := registry.EnsureOfflineRegistration(testEnrollmentStartRequest(t, "host-enrolled", "/work/enrolled"))
	require.NoError(t, err)
	oldLink := newFakeLink()
	oldRegistration, err := registry.RegisterAuthenticated(testRegisterParams("host-enrolled", "/work/enrolled"), oldLink, RegistrationPrincipal{
		Mode:           RegistrationAuthKey,
		CredentialID:   "credential-old",
		RunnerID:       offline.ID,
		HostInstanceID: "host-enrolled",
		WorkspacePath:  "/work/enrolled",
	})
	require.NoError(t, err)
	assert.Equal(t, 1, authorizer.credentialRequestCount)
	assert.Equal(t, "credential-old", authorizer.credentialID)
	assert.Equal(t, offline.ID, authorizer.runnerID)

	registry.DisconnectRunnerExceptCredential(oldRegistration.RunnerID, "credential-new", errors.New("credential replaced"))
	assert.True(t, oldLink.isClosed())
	runner, ok := registry.Runner(oldRegistration.RunnerID)
	require.True(t, ok)
	assert.False(t, runner.Connected)

	newLink := newFakeLink()
	newRegistration, err := registry.RegisterAuthenticated(testRegisterParams("host-enrolled", "/work/enrolled"), newLink, RegistrationPrincipal{
		Mode:           RegistrationAuthKey,
		CredentialID:   "credential-new",
		RunnerID:       offline.ID,
		HostInstanceID: "host-enrolled",
		WorkspacePath:  "/work/enrolled",
	})
	require.NoError(t, err)
	registry.DisconnectRunnerExceptCredential(newRegistration.RunnerID, "credential-new", errors.New("credential replaced"))
	assert.False(t, newLink.isClosed())

	authorizer.credentialActive = false
	_, err = registry.RegisterAuthenticated(testRegisterParams("host-enrolled", "/work/enrolled"), newFakeLink(), RegistrationPrincipal{
		Mode:           RegistrationAuthKey,
		CredentialID:   "credential-revoked",
		RunnerID:       offline.ID,
		HostInstanceID: "host-enrolled",
		WorkspacePath:  "/work/enrolled",
	})
	require.ErrorContains(t, err, "invalid or revoked")
}

func TestEnsureOfflineRegistrationPreservesIdentityAndRequiresStoppedRunner(t *testing.T) {
	registry := newTestRegistry(t)
	enrollment := testEnrollmentStartRequest(t, "host-one", "/work/project")
	enrollment.DisplayName = "first"
	offline, err := registry.EnsureOfflineRegistration(enrollment)
	require.NoError(t, err)
	assert.Equal(t, RunnerStatusOffline, offline.Status)

	registration, err := registry.RegisterAuthenticated(testRegisterParams("host-one", "/work/project"), newFakeLink(), RegistrationPrincipal{
		Mode:           RegistrationAuthKey,
		CredentialID:   "credential-one",
		RunnerID:       offline.ID,
		HostInstanceID: "host-one",
		WorkspacePath:  "/work/project",
	})
	require.NoError(t, err)
	live, found := registry.Runner(registration.RunnerID)
	require.True(t, found)
	enrollment.DisplayName = "second"
	_, err = registry.EnsureOfflineRegistration(enrollment)
	require.ErrorIs(t, err, ErrRunnerConnected)
	replacementTarget, err := registry.EnsureEnrollmentRegistration(enrollment, true)
	require.NoError(t, err)
	assert.Equal(t, offline.ID, replacementTarget.ID)
	assert.True(t, replacementTarget.Connected)
	assert.Equal(t, live.DisplayName, replacementTarget.DisplayName)

	registry.Detach(registration.RunnerID, registration.ConnectionID, registration.Generation, context.Canceled)
	updated, err := registry.EnsureOfflineRegistration(enrollment)
	require.NoError(t, err)
	assert.Equal(t, offline.ID, updated.ID)
	assert.Equal(t, "second", updated.DisplayName)
}

func TestCommitEnrollmentRegistrationPublishesOnlyAfterDurableCommit(t *testing.T) {
	registry := newTestRegistry(t)
	enrollment := testEnrollmentStartRequest(t, "host-commit", "/work/commit")
	commitErr := errors.New("approval rejected")
	var rejectedCandidate Runner

	_, err := registry.CommitEnrollmentRegistration(enrollment, false, func(candidate Runner) error {
		rejectedCandidate = candidate
		return commitErr
	})
	require.ErrorIs(t, err, commitErr)
	assert.NotEmpty(t, rejectedCandidate.ID)
	assert.Empty(t, registry.Runners())

	committed, err := registry.CommitEnrollmentRegistration(enrollment, false, func(candidate Runner) error {
		assert.NotEqual(t, rejectedCandidate.ID, candidate.ID)
		return nil
	})
	require.NoError(t, err)
	stored, found := registry.Runner(committed.ID)
	require.True(t, found)
	assert.Equal(t, enrollment.Host.InstanceID, stored.Host.InstanceID)
	assert.Equal(t, enrollment.Workspace.Path, stored.Workspace.Path)
}

func TestRegisterPersistenceFailureDoesNotPublishRunner(t *testing.T) {
	persistence := &testPersistence{saveRunnerErr: errors.New("save failed")}
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })

	params := testRegisterParams("host-one", "/work/project")
	_, err = registry.Register(params, newFakeLink())
	require.ErrorContains(t, err, "save failed")
	assert.Empty(t, registry.Runners())

	persistence.saveRunnerErr = nil
	registration, err := registry.Register(params, newFakeLink())
	require.NoError(t, err)
	assert.NotEmpty(t, registration.RunnerID)
	assert.Len(t, registry.Runners(), 1)
}

func TestReconnectPersistenceFailureKeepsPriorGenerationAndRun(t *testing.T) {
	persistence := &testPersistence{}
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		persistence.saveRunnerAndRunErr = nil
		_ = registry.Close()
	})

	firstLink := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), firstLink)
	require.NoError(t, err)
	configureManifestLink(t, firstLink, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)

	persistence.saveRunnerAndRunErr = errors.New("transaction failed")
	_, err = registry.Register(testRegisterParams("host-one", "/work/project"), newFakeLink())
	require.ErrorContains(t, err, "transaction failed")

	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, registration.Generation, runner.Generation)
	assert.Equal(t, registration.ConnectionID, runner.ConnectionID)
	assert.Equal(t, "run-one", runner.ActiveRunID)
	assert.False(t, firstLink.isClosed())
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusRunning, run.Status)
}

func TestHeartbeatStateGatesScheduling(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)

	err = registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerState("future"),
	})
	require.ErrorContains(t, err, "unsupported runner state")
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusConnecting, runner.Status)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.ErrorContains(t, err, "initial heartbeat")

	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateError,
	}))
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusError, runner.Status)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-two", "conversation-two"))
	require.ErrorContains(t, err, "runner is not available")
}

func TestHeartbeatUpdatesLiveStateWithoutWritingSQLiteState(t *testing.T) {
	now := time.Date(2026, time.August, 8, 12, 0, 0, 0, time.UTC)
	persistence := &testPersistence{}
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		Now:               func() time.Time { return now },
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), newFakeLink())
	require.NoError(t, err)
	writesAfterRegistration := persistence.saveRunnerCalls
	persistedHeartbeat := persistence.state.Runners[0].LastHeartbeatAt

	now = now.Add(time.Minute)
	markRunnerReady(t, registry, registration)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, now, runner.LastHeartbeatAt)
	assert.Equal(t, writesAfterRegistration, persistence.saveRunnerCalls)
	assert.Equal(t, persistedHeartbeat, persistence.state.Runners[0].LastHeartbeatAt)
}

func TestHeartbeatAllowsOpeningRunNotYetReportedByRunner(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)

	openStarted := make(chan struct{})
	releaseOpen := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseOpen) }) })
	link.mu.Lock()
	manifestCall := link.call
	link.call = func(ctx context.Context, method string, params any, result any) error {
		if method == protocol.MethodRunOpen {
			close(openStarted)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-releaseOpen:
			}
		}
		return manifestCall(ctx, method, params, result)
	}
	link.mu.Unlock()

	type openResult struct {
		manifest runnerpayload.Manifest
		err      error
	}
	opened := make(chan openResult, 1)
	go func() {
		manifest, openErr := registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
		opened <- openResult{manifest: manifest, err: openErr}
	}()
	select {
	case <-openStarted:
	case <-time.After(time.Second):
		t.Fatal("run.open did not reach the runner")
	}

	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateIdle,
	}))
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusBusy, runner.Status)
	assert.Equal(t, []string{"run-one"}, runner.ActiveRunIDs)

	releaseOnce.Do(func() { close(releaseOpen) })
	select {
	case result := <-opened:
		require.NoError(t, result.err)
		assert.Equal(t, "run-one", result.manifest.RunID)
	case <-time.After(time.Second):
		t.Fatal("run.open did not finish after the runner was released")
	}
	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
}

func TestHeartbeatRunMismatchDoesNotSuppressConnectionLiveness(t *testing.T) {
	now := time.Date(2026, time.August, 10, 12, 0, 0, 0, time.UTC)
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		Now:               func() time.Time { return now },
		NewID:             sequentialIDs(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)

	now = now.Add(time.Minute)
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateIdle,
	}))
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, now, runner.LastHeartbeatAt)
	assert.Equal(t, RunnerStatusBusy, runner.Status)
	assert.Equal(t, []string{"run-one"}, runner.ActiveRunIDs)
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusRunning, run.Status)
	assert.False(t, link.isClosed())

	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	now = now.Add(time.Minute)
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:     registration.RunnerID,
		Generation:   registration.Generation,
		State:        protocol.RunnerStateRunning,
		ActiveRunIDs: []string{"stale-run"},
	}))
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, now, runner.LastHeartbeatAt)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.Empty(t, runner.ActiveRunIDs)
}

func TestMalformedHeartbeatRunSetStillRefreshesConnectionLiveness(t *testing.T) {
	now := time.Date(2026, time.August, 10, 12, 0, 0, 0, time.UTC)
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		Now:               func() time.Time { return now },
		NewID:             sequentialIDs(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), newFakeLink())
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)

	now = now.Add(time.Minute)
	err = registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:       registration.RunnerID,
		Generation:     registration.Generation,
		State:          protocol.RunnerStateRunning,
		ActiveRunIDs:   []string{"duplicate-run", "duplicate-run"},
		ManifestDigest: "digest-after-malformed-heartbeat",
	})
	require.ErrorContains(t, err, "duplicate run")
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, now, runner.LastHeartbeatAt)
	assert.Equal(t, "digest-after-malformed-heartbeat", runner.ManifestDigest)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
}

func TestHeartbeatReleasesRunAfterConsecutiveOmissions(t *testing.T) {
	registry := newTestRegistry(t)
	lostConversations := make(chan string, 1)
	registry.SetEnvironmentErrorHandler(func(conversationID string) {
		lostConversations <- conversationID
	})
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)

	missingHeartbeat := protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateIdle,
	}
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, missingHeartbeat))
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusRunning, run.Status)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusBusy, runner.Status)
	assert.Equal(t, []string{"run-one"}, runner.ActiveRunIDs)

	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, missingHeartbeat))
	run, ok = registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusRunning, run.Status)

	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, missingHeartbeat))
	run, ok = registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusLost, run.Status)
	assert.Contains(t, run.Error, "3 consecutive heartbeats")
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.Empty(t, runner.ActiveRunIDs)
	select {
	case conversationID := <-lostConversations:
		assert.Equal(t, "conversation-one", conversationID)
	case <-time.After(time.Second):
		t.Fatal("missing run reconciliation did not cancel the owning conversation")
	}

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-replacement", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, registry.CloseRun(t.Context(), "run-replacement", RunStatusSucceeded, nil))
}

func TestOpenRunReloadRequiresRunnerCapability(t *testing.T) {
	for _, supported := range []bool{false, true} {
		t.Run(fmt.Sprint(supported), func(t *testing.T) {
			registry := newTestRegistry(t)
			link := newFakeLink()
			registrationParams := testRegisterParams("host", "/work/project")
			registrationParams.Capabilities.Reload = supported
			registration, err := registry.Register(registrationParams, link)
			require.NoError(t, err)
			markRunnerReady(t, registry, registration)
			configureManifestLink(t, link, registration)
			openCalls := 0
			call := link.call
			link.call = func(ctx context.Context, method string, value, result any) error {
				if method == protocol.MethodRunOpen {
					openCalls++
					assert.Equal(t, supported, value.(protocol.RunOpenParams).Reload)
				}
				return call(ctx, method, value, result)
			}
			params := testRunOpenParams("run", "conversation")
			params.Reload = true
			_, err = registry.OpenRun(t.Context(), registration.RunnerID, params)
			if !supported {
				require.ErrorContains(t, err, "does not support reload; update the runner")
				assert.Zero(t, openCalls)
				_, exists := registry.Run("run")
				assert.False(t, exists)
				_, exists = registry.affinities.get("conversation")
				assert.False(t, exists, "rejection must not reserve conversation ownership")
				params.Reload = false
				_, err = registry.OpenRun(t.Context(), registration.RunnerID, params)
			}
			require.NoError(t, err)
			assert.Equal(t, 1, openCalls)
			require.NoError(t, registry.CloseRun(t.Context(), "run", RunStatusSucceeded, nil))
		})
	}
}

func TestOpenRunReservationFailureRollsBackPendingAffinityAndCapacity(t *testing.T) {
	persistence := &testPersistence{}
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		persistence.saveRunnerAndRunErr = nil
		_ = registry.Close()
	})
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)

	persistence.saveRunnerAndRunErr = errors.New("reservation failed")
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.ErrorContains(t, err, "reservation failed")
	_, ok := registry.RunnerForConversation("conversation-one")
	assert.False(t, ok)
	_, ok = registry.Run("run-one")
	assert.False(t, ok)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.Empty(t, runner.ActiveRunID)
}

func TestReloadRunFencesAndPersistsReplacement(t *testing.T) {
	for _, outcome := range []string{"success", "refusal", "invalid revision", "transport error", "persistence error", "canceled", "cancel error", "close error"} {
		t.Run(outcome, func(t *testing.T) {
			registry := newTestRegistry(t)
			persistence := &testPersistence{}
			registry.persistence = persistence
			link := newFakeLink()
			registration, err := registry.Register(testRegisterParams("reload-host", "/work/project"), link)
			require.NoError(t, err)
			configureManifestLink(t, link, registration)
			markRunnerReady(t, registry, registration)
			params := testRunOpenParams("reload-run", "reload-conversation")
			params.EnvironmentReload = true
			manifest, err := registry.OpenRun(t.Context(), registration.RunnerID, params)
			require.NoError(t, err)
			_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("other-run", "other-conversation"))
			require.NoError(t, err)
			before, _ := registry.Run(params.RunID)
			request := protocol.RunReloadParams{RunID: params.RunID, ExpectedEnvironmentRevision: 1}
			_, finish, err := registry.beginEnvironmentOperation(params.RunID, 1)
			require.NoError(t, err)
			busy, err := registry.ReloadRun(t.Context(), request)
			require.NoError(t, err)
			assert.Contains(t, busy.Refusal, "operations are active")
			finish()
			var cleanupCalls []string
			link.call = func(ctx context.Context, method string, callParams any, result any) error {
				switch method {
				case protocol.MethodRunReload:
					_, err := registry.ReloadRun(ctx, request)
					assert.ErrorContains(t, err, "reloading")
					_, err = registry.ExecuteTool(ctx, runnerpayload.ToolExecuteParams{RunID: params.RunID, EnvironmentRevision: 1}, nil)
					assert.ErrorContains(t, err, "reloading")
					err = registry.CallRun(ctx, params.RunID, protocol.MethodLifecycleDispatch, runnerpayload.LifecycleDispatchParams{RunID: params.RunID, EnvironmentRevision: 1}, nil)
					assert.ErrorContains(t, err, "reloading")
					require.NoError(t, registry.CallRun(ctx, "other-run", protocol.MethodCommandExecute, runnerpayload.CommandExecuteParams{RunID: "other-run"}, nil))
					err = registry.CallRun(ctx, params.RunID, protocol.MethodUISurfaceInput, runnerpayload.UISurfaceInputParams{RunID: params.RunID}, nil)
					assert.ErrorContains(t, err, "reloading")
					replacement := manifest
					replacement.EnvironmentRevision++
					*result.(*runnerpayload.RunReloadResult) = runnerpayload.RunReloadResult{Manifest: replacement, Warning: "failed to start extension broken"}
					switch outcome {
					case "refusal":
						result.(*runnerpayload.RunReloadResult).Refusal = "background workers retained"
					case "invalid revision":
						result.(*runnerpayload.RunReloadResult).Manifest.EnvironmentRevision = 1
					case "transport error", "cancel error", "close error":
						return errors.New("lost reply")
					case "persistence error":
						persistence.saveRunnerAndRunErr = errors.New("disk full")
					case "canceled":
						require.NoError(t, registry.CancelRun(ctx, params.RunID, "user stopped"))
					}
				case protocol.MethodRunCancel:
					cleanupCalls = append(cleanupCalls, method)
					assert.Equal(t, params.RunID, callParams.(protocol.RunCancelParams).RunID)
					if outcome != "canceled" {
						_, bounded := ctx.Deadline()
						assert.True(t, bounded)
					}
					if outcome == "cancel error" {
						return context.DeadlineExceeded
					}
				case protocol.MethodRunClose:
					cleanupCalls = append(cleanupCalls, method)
					assert.Equal(t, params.RunID, callParams.(protocol.RunCloseParams).RunID)
					_, bounded := ctx.Deadline()
					assert.True(t, bounded)
					assert.NoError(t, ctx.Err(), "close gets a fresh cleanup deadline")
					if outcome == "close error" {
						return errors.New("close failed")
					}
				}
				return nil
			}
			result, err := registry.ReloadRun(t.Context(), request)
			persistence.saveRunnerAndRunErr = nil
			after, _ := registry.Run(params.RunID)
			switch outcome {
			case "success":
				require.NoError(t, err)
				assert.Equal(t, manifest.Digest, result.Manifest.Digest, "revision is independent of schema digest")
				assert.Equal(t, "failed to start extension broken", result.Warning, "skipped extensions are reported with the committed snapshot")
				var persisted runnerpayload.Manifest
				require.NoError(t, json.Unmarshal([]byte(after.ManifestJSON), &persisted))
				assert.Equal(t, int64(2), persisted.EnvironmentRevision)
				assert.Equal(t, RunStatusRunning, after.Status)
				_, err = registry.ReloadRun(t.Context(), request)
				assert.ErrorContains(t, err, "revision is stale")
				err = registry.CallRun(t.Context(), params.RunID, protocol.MethodCommandExecute, runnerpayload.CommandExecuteParams{EnvironmentRevision: 1}, nil)
				assert.ErrorContains(t, err, "revision is stale")
				require.NoError(t, registry.CallRun(t.Context(), params.RunID, protocol.MethodCommandExecute, runnerpayload.CommandExecuteParams{EnvironmentRevision: 2}, nil))
				require.NoError(t, registry.CallRun(t.Context(), params.RunID, protocol.MethodUISurfaceInput, runnerpayload.UISurfaceInputParams{RunID: params.RunID}, nil))
			case "refusal":
				require.NoError(t, err)
				assert.NotEmpty(t, result.Refusal)
				assert.Equal(t, before, after)
			default:
				require.Error(t, err)
				assert.Equal(t, before.ManifestJSON, after.ManifestJSON, "never publish an uncertain replacement")
				expectedCleanup := []string{protocol.MethodRunCancel, protocol.MethodRunClose}
				switch outcome {
				case "canceled":
					expectedCleanup = append([]string{protocol.MethodRunCancel}, expectedCleanup...)
					assert.Equal(t, RunStatusCanceled, after.Status)
				case "cancel error", "close error":
					assert.Equal(t, RunStatusLost, after.Status)
					assert.ErrorContains(t, err, "uncertain")
					assert.ErrorContains(t, err, "lost reply")
				default:
					assert.Equal(t, RunStatusFailed, after.Status)
				}
				assert.Equal(t, expectedCleanup, cleanupCalls, "cancel retained workers before closing, even if cancellation fails")
			}
			other, _ := registry.Run("other-run")
			assert.Equal(t, RunStatusRunning, other.Status)
			assert.False(t, link.isClosed(), "reload failure must not disconnect other conversations")
		})
	}
}

func TestOpenRunSupportsRunnerConcurrencyAndEnforcesConversationAffinity(t *testing.T) {
	registry := newTestRegistry(t)
	firstLink := newFakeLink()
	firstRegistration, err := registry.Register(testRegisterParams("host-one", "/work/one"), firstLink)
	require.NoError(t, err)
	configureManifestLink(t, firstLink, firstRegistration)
	markRunnerReady(t, registry, firstRegistration)

	params := testRunOpenParams("run-one", "conversation-one")
	manifest, err := registry.OpenRun(t.Context(), firstRegistration.RunnerID, params)
	require.NoError(t, err)
	assert.Equal(t, "run-one", manifest.RunID)

	secondManifest, err := registry.OpenRun(t.Context(), firstRegistration.RunnerID, testRunOpenParams("run-two", "conversation-two"))
	require.NoError(t, err)
	assert.Equal(t, "run-two", secondManifest.RunID)
	runner, ok := registry.Runner(firstRegistration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusBusy, runner.Status)
	assert.Empty(t, runner.ActiveRunID)
	assert.Equal(t, []string{"run-one", "run-two"}, runner.ActiveRunIDs)
	require.NoError(t, registry.Heartbeat(firstRegistration.RunnerID, firstRegistration.ConnectionID, firstRegistration.Generation, protocol.HeartbeatParams{
		RunnerID:     firstRegistration.RunnerID,
		Generation:   firstRegistration.Generation,
		State:        protocol.RunnerStateRunning,
		ActiveRunIDs: []string{"run-two", "run-one"},
	}))

	secondLink := newFakeLink()
	secondRegistration, err := registry.Register(testRegisterParams("host-two", "/work/two"), secondLink)
	require.NoError(t, err)
	configureManifestLink(t, secondLink, secondRegistration)
	markRunnerReady(t, registry, secondRegistration)
	_, err = registry.OpenRun(t.Context(), secondRegistration.RunnerID, testRunOpenParams("run-three", "conversation-one"))
	assert.ErrorContains(t, err, "conversation is bound to runner")

	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusSucceeded, run.Status)
	var persistedManifest runnerpayload.Manifest
	require.NoError(t, json.Unmarshal([]byte(run.ManifestJSON), &persistedManifest))
	assert.Equal(t, manifest, persistedManifest)
	runner, ok = registry.Runner(firstRegistration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusBusy, runner.Status)
	assert.Equal(t, "run-two", runner.ActiveRunID)
	assert.Equal(t, []string{"run-two"}, runner.ActiveRunIDs)
	require.NoError(t, registry.CloseRun(t.Context(), "run-two", RunStatusSucceeded, nil))
	runner, ok = registry.Runner(firstRegistration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.Empty(t, runner.ActiveRunID)
	assert.Empty(t, runner.ActiveRunIDs)
}

func TestOpenRunOutsideStartupWorkspacePreservesRunnerManifestDigest(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:       registration.RunnerID,
		Generation:     registration.Generation,
		State:          protocol.RunnerStateIdle,
		ManifestDigest: "sha256:startup",
	}))
	link.call = func(_ context.Context, method string, params any, result any) error {
		switch method {
		case protocol.MethodRunOpen:
			request := params.(protocol.RunOpenParams)
			manifest := runnerpayload.Manifest{
				ProtocolVersion:  protocol.Version,
				RunnerID:         registration.RunnerID,
				RunID:            request.RunID,
				Generation:       registration.Generation,
				WorkingDirectory: "/work/other-project",
			}
			digest, digestErr := runnerpayload.ComputeManifestDigest(manifest)
			require.NoError(t, digestErr)
			manifest.Digest = digest
			*result.(*runnerpayload.Manifest) = manifest
		case protocol.MethodRunClose:
			return nil
		default:
			return fmt.Errorf("unexpected method %s", method)
		}
		return nil
	}

	params := testRunOpenParams("run-one", "conversation-one")
	params.CWD = "/work/other-project"
	manifest, err := registry.OpenRun(t.Context(), registration.RunnerID, params)
	require.NoError(t, err)
	assert.Equal(t, "/work/other-project", manifest.WorkingDirectory)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, "sha256:startup", runner.ManifestDigest)
	require.NoError(t, registry.CloseRun(t.Context(), params.RunID, RunStatusSucceeded, nil))
}

func TestClosingConcurrentRunPreservesRunnerErrorState(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-two", "conversation-two"))
	require.NoError(t, err)
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:     registration.RunnerID,
		Generation:   registration.Generation,
		State:        protocol.RunnerStateError,
		ActiveRunIDs: []string{"run-one", "run-two"},
	}))

	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusError, runner.Status)
	assert.Equal(t, []string{"run-two"}, runner.ActiveRunIDs)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-three", "conversation-three"))
	require.ErrorContains(t, err, "runner is not available: error")

	require.NoError(t, registry.CloseRun(t.Context(), "run-two", RunStatusSucceeded, nil))
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusError, runner.Status)
	assert.Empty(t, runner.ActiveRunIDs)
}

func TestReconnectMarksAllActiveRunsLost(t *testing.T) {
	registry := newTestRegistry(t)
	firstLink := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), firstLink)
	require.NoError(t, err)
	configureManifestLink(t, firstLink, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-two", "conversation-two"))
	require.NoError(t, err)

	params := testRegisterParams("host-one", "/work/project")
	params.RunnerID = registration.RunnerID
	second, err := registry.Register(params, newFakeLink())
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Generation)

	for _, runID := range []string{"run-one", "run-two"} {
		run, ok := registry.Run(runID)
		require.True(t, ok)
		assert.Equal(t, RunStatusLost, run.Status)
		assert.Contains(t, run.Error, "replaced")
	}
}

func TestConnectionLossCancelsTheActiveConversation(t *testing.T) {
	registry := newTestRegistry(t)
	canceled := make(chan string, 1)
	registry.SetEnvironmentErrorHandler(func(conversationID string) {
		canceled <- conversationID
	})
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)

	link.mu.Lock()
	link.err = errors.New("connection reset")
	link.mu.Unlock()
	require.NoError(t, link.Close())

	select {
	case conversationID := <-canceled:
		assert.Equal(t, "conversation-one", conversationID)
	case <-time.After(time.Second):
		t.Fatal("connection loss did not cancel the active conversation")
	}
	require.Eventually(t, func() bool {
		run, ok := registry.Run("run-one")
		return ok && run.Status == RunStatusLost
	}, time.Second, time.Millisecond)
}

func TestRunLeaseWatchdogReleasesCapacityAfterOwnerContextEnds(t *testing.T) {
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		RunLeaseGrace:     5 * time.Millisecond,
		NewID:             sequentialIDs(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	statusAtCancellation := make(chan RunStatus, 1)
	registry.SetEnvironmentErrorHandler(func(string) {
		run, _ := registry.Run("run-one")
		statusAtCancellation <- run.Status
	})

	runCtx, cancel := context.WithCancel(t.Context())
	_, err = registry.OpenRun(runCtx, registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	cancel()
	select {
	case status := <-statusAtCancellation:
		assert.Equal(t, RunStatusCanceled, status)
	case <-time.After(time.Second):
		t.Fatal("run lease expiry did not cancel the owning conversation")
	}

	require.Eventually(t, func() bool {
		run, runOK := registry.Run("run-one")
		runner, runnerOK := registry.Runner(registration.RunnerID)
		return runOK && runnerOK && run.Status == RunStatusCanceled && runner.Status == RunnerStatusIdle && runner.ActiveRunID == ""
	}, time.Second, time.Millisecond)
}

func TestRunLeaseCleanupFailureDoesNotDetachOtherRuns(t *testing.T) {
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		RunLeaseGrace:     5 * time.Millisecond,
		NewID:             sequentialIDs(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)

	expiringCtx, cancelExpiring := context.WithCancel(t.Context())
	_, err = registry.OpenRun(expiringCtx, registration.RunnerID, testRunOpenParams("run-expiring", "conversation-expiring"))
	require.NoError(t, err)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-healthy", "conversation-healthy"))
	require.NoError(t, err)

	link.mu.Lock()
	previousCall := link.call
	link.call = func(ctx context.Context, method string, params any, result any) error {
		if method == protocol.MethodRunClose && params.(protocol.RunCloseParams).RunID == "run-expiring" {
			return errors.New("run cleanup timed out")
		}
		return previousCall(ctx, method, params, result)
	}
	link.mu.Unlock()
	cancelExpiring()

	require.Eventually(t, func() bool {
		expiring, expiringOK := registry.Run("run-expiring")
		healthy, healthyOK := registry.Run("run-healthy")
		runner, runnerOK := registry.Runner(registration.RunnerID)
		return expiringOK && healthyOK && runnerOK &&
			expiring.Status == RunStatusLost &&
			healthy.Status == RunStatusRunning &&
			runner.Connected && runner.Status == RunnerStatusBusy &&
			len(runner.ActiveRunIDs) == 1 && runner.ActiveRunIDs[0] == "run-healthy"
	}, time.Second, time.Millisecond)
	assert.False(t, link.isClosed())
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-replacement", "conversation-expiring"))
	require.NoError(t, err)
	require.NoError(t, registry.CloseRun(t.Context(), "run-replacement", RunStatusSucceeded, nil))
	require.NoError(t, registry.CloseRun(t.Context(), "run-healthy", RunStatusSucceeded, nil))
}

func TestCloseRunCleanupFailureDoesNotPoisonOtherRuns(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-failing", "conversation-failing"))
	require.NoError(t, err)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-healthy", "conversation-healthy"))
	require.NoError(t, err)

	link.mu.Lock()
	previousCall := link.call
	link.call = func(ctx context.Context, method string, params any, result any) error {
		if method == protocol.MethodRunClose && params.(protocol.RunCloseParams).RunID == "run-failing" {
			return errors.New("run cleanup failed")
		}
		return previousCall(ctx, method, params, result)
	}
	link.mu.Unlock()

	require.ErrorContains(t, registry.CloseRun(t.Context(), "run-failing", RunStatusFailed, errors.New("agent failed")), "run cleanup failed")
	failing, ok := registry.Run("run-failing")
	require.True(t, ok)
	assert.Equal(t, RunStatusLost, failing.Status)
	assert.Contains(t, failing.Error, "agent failed")
	assert.Contains(t, failing.Error, "runner cleanup was not confirmed: run cleanup failed")
	healthy, ok := registry.Run("run-healthy")
	require.True(t, ok)
	assert.Equal(t, RunStatusRunning, healthy.Status)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.True(t, runner.Connected)
	assert.Equal(t, RunnerStatusBusy, runner.Status)
	assert.Equal(t, []string{"run-healthy"}, runner.ActiveRunIDs)
	assert.False(t, link.isClosed())
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-replacement", "conversation-failing"))
	require.NoError(t, err)
	require.NoError(t, registry.CloseRun(t.Context(), "run-replacement", RunStatusSucceeded, nil))
	require.NoError(t, registry.CloseRun(t.Context(), "run-healthy", RunStatusSucceeded, nil))
}

func TestStaleOpenFailureCannotPoisonReplacementGeneration(t *testing.T) {
	registry := newTestRegistry(t)
	firstLink := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), firstLink)
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)
	openStarted := make(chan struct{})
	releaseOpen := make(chan struct{})
	firstLink.mu.Lock()
	firstLink.call = func(_ context.Context, method string, _ any, _ any) error {
		if method == protocol.MethodRunOpen {
			close(openStarted)
			<-releaseOpen
		}
		return protocol.ErrPeerClosed
	}
	firstLink.mu.Unlock()

	openDone := make(chan error, 1)
	go func() {
		_, openErr := registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
		openDone <- openErr
	}()
	select {
	case <-openStarted:
	case <-time.After(time.Second):
		t.Fatal("run.open did not start")
	}

	params := testRegisterParams("host-one", "/work/project")
	params.RunnerID = registration.RunnerID
	secondLink := newFakeLink()
	second, err := registry.Register(params, secondLink)
	require.NoError(t, err)
	markRunnerReady(t, registry, second)
	close(releaseOpen)
	require.ErrorContains(t, <-openDone, "open state is uncertain")

	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.True(t, runner.Connected)
	assert.Equal(t, second.Generation, runner.Generation)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusLost, run.Status)
	assert.Contains(t, run.Error, "replaced")
}

func TestExecuteToolRecordsReportedMetrics(t *testing.T) {
	for _, test := range []struct {
		name       string
		outcome    string
		duration   time.Duration
		rpcFailure bool
		lost       bool
		wantMetric bool
	}{
		{name: "success", outcome: "success", duration: 2 * time.Second, wantMetric: true},
		{
			name: "reported RPC failure", outcome: "error", duration: 2 * time.Second,
			rpcFailure: true, wantMetric: true,
		},
		{name: "older runner without report"},
		{name: "invalid outcome", outcome: "private error text", duration: time.Second},
		{name: "negative duration", outcome: "success", duration: -1},
		{name: "lost connection", lost: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			collect := telemetrytest.NewMetricsRecorder(t)
			registry, link, _ := newModelHelperRegistry(t)
			var report *runnerpayload.ToolExecutionMetrics
			if test.outcome != "" {
				report = &runnerpayload.ToolExecutionMetrics{
					DurationNS: int64(test.duration),
					Outcome:    test.outcome,
				}
			}
			link.mu.Lock()
			link.call = func(_ context.Context, method string, _, result any) error {
				require.Equal(t, protocol.MethodToolExecute, method)
				if test.lost {
					return protocol.ErrPeerClosed
				}
				if test.rpcFailure {
					// Match the generic JSON data decoded by the wire protocol.
					var data any
					payload := mustRegistryJSON(t, map[string]any{"metrics": report})
					require.NoError(t, json.Unmarshal(payload, &data))
					return &protocol.RPCError{
						Code:    protocol.ErrorCodeInternal,
						Message: "private tool error",
						Data:    data,
					}
				}
				*result.(*runnerpayload.ToolExecuteResult) = runnerpayload.ToolExecuteResult{
					Metrics: report,
				}
				return nil
			}
			link.mu.Unlock()
			_, err := registry.ExecuteTool(t.Context(), runnerpayload.ToolExecuteParams{
				RunID:      "run-one",
				ToolCallID: "private-call-id",
				Name:       "bash",
				Input:      json.RawMessage(`{"command":"private input"}`),
			}, nil)
			assert.Equal(t, test.rpcFailure || test.lost, err != nil)
			metrics := collect()
			if !test.wantMetric {
				assert.Empty(t, metrics)
				return
			}
			assertReportedToolMetrics(t, metrics, "bash", false, test.outcome, 2)
		})
	}
}

func assertReportedToolMetrics(
	t *testing.T,
	metrics map[string]metricdata.Metrics,
	name string,
	nested bool,
	outcome string,
	durationSeconds float64,
) {
	t.Helper()
	require.Len(t, metrics, 2)
	wantAttributes := attribute.NewSet(
		attribute.String("gen_ai.tool.name", name),
		attribute.Bool("kodelet.tool.nested", nested),
		attribute.String("outcome", outcome),
	)
	executions := metrics["kodelet.tool.executions"]
	assert.Equal(t, "{execution}", executions.Unit)
	sum, ok := executions.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	require.Len(t, sum.DataPoints, 1)
	assert.Equal(t, int64(1), sum.DataPoints[0].Value)
	assert.Equal(t, wantAttributes, sum.DataPoints[0].Attributes)
	duration := metrics["kodelet.tool.duration"]
	assert.Equal(t, "s", duration.Unit)
	histogram, ok := duration.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, histogram.DataPoints, 1)
	assert.Equal(t, uint64(1), histogram.DataPoints[0].Count)
	assert.Equal(t, durationSeconds, histogram.DataPoints[0].Sum)
	assert.Equal(t, wantAttributes, histogram.DataPoints[0].Attributes)
}

func TestExecuteToolRoutesMonotonicUpdates(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)

	link.mu.Lock()
	link.call = func(_ context.Context, method string, params any, result any) error {
		require.Equal(t, protocol.MethodToolExecute, method)
		request := params.(runnerpayload.ToolExecuteParams)
		assert.True(t, request.WantUpdates)
		wrongRequest := runnerpayload.ToolUpdateParams{RunID: request.RunID, RequestID: "fake:old-request", ToolCallID: request.ToolCallID, Sequence: 10}
		assert.ErrorContains(t, registry.DeliverToolUpdate(registration.RunnerID, registration.ConnectionID, registration.Generation, wrongRequest), "request id is stale")
		update := runnerpayload.ToolUpdateParams{RunID: request.RunID, RequestID: "fake:request", ToolCallID: request.ToolCallID, Sequence: 1}
		require.NoError(t, registry.DeliverToolUpdate(registration.RunnerID, registration.ConnectionID, registration.Generation, update))
		assert.ErrorContains(t, registry.DeliverToolUpdate(registration.RunnerID, registration.ConnectionID, registration.Generation, update), "sequence is stale")
		*result.(*runnerpayload.ToolExecuteResult) = runnerpayload.ToolExecuteResult{Input: request.Input}
		return nil
	}
	link.mu.Unlock()

	var updates []uint64
	_, err = registry.ExecuteTool(t.Context(), runnerpayload.ToolExecuteParams{
		RunID:      "run-one",
		ToolCallID: "call-one",
		Name:       "bash",
		Input:      json.RawMessage(`{"command":"true"}`),
	}, func(update runnerpayload.ToolUpdateParams) {
		updates = append(updates, update.Sequence)
	})
	require.NoError(t, err)
	assert.Equal(t, []uint64{1}, updates)

	link.mu.Lock()
	link.call = func(context.Context, string, any, any) error {
		return protocol.ErrPeerClosed
	}
	link.mu.Unlock()
	_, err = registry.ExecuteTool(t.Context(), runnerpayload.ToolExecuteParams{
		RunID:      "run-one",
		ToolCallID: "call-two",
		Name:       "bash",
		Input:      json.RawMessage(`{"command":"touch result"}`),
	}, nil)
	require.ErrorContains(t, err, "side effects are uncertain")

	link.mu.Lock()
	link.call = func(context.Context, string, any, any) error {
		return &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: "tool rejected"}
	}
	link.mu.Unlock()
	_, err = registry.ExecuteTool(t.Context(), runnerpayload.ToolExecuteParams{
		RunID:      "run-one",
		ToolCallID: "call-three",
		Name:       "bash",
		Input:      json.RawMessage(`{"command":"false"}`),
	}, nil)
	require.ErrorContains(t, err, "tool rejected")
	assert.NotContains(t, err.Error(), "side effects are uncertain")
}

func TestHeartbeatTimeoutMarksRunnerOffline(t *testing.T) {
	now := time.Now().UTC()
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		Now:               func() time.Time { return now },
		NewID:             sequentialIDs(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)

	now = now.Add(3 * time.Hour)
	registry.expireStaleConnections()
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.True(t, runner.Connected)
	assert.Equal(t, RunnerStatusConnecting, runner.Status)
	assert.False(t, link.isClosed())
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.ErrorContains(t, err, "initial heartbeat")

	markRunnerReady(t, registry, registration)
	now = now.Add(3 * time.Hour)
	registry.expireStaleConnections()
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.False(t, runner.Connected)
	assert.Equal(t, RunnerStatusOffline, runner.Status)
	assert.True(t, link.isClosed())
}

func TestManifestChangedIsExposedUntilTheNextRunPinsIt(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)

	require.NoError(t, registry.ManifestChanged(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.ManifestChangedParams{
		RunnerID:       registration.RunnerID,
		Generation:     registration.Generation,
		ManifestDigest: "sha256:changed",
	}))
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.True(t, runner.ManifestChanged)
	assert.Equal(t, "sha256:changed", runner.ManifestDigest)

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.False(t, runner.ManifestChanged)
}

func TestSessionRequiresRegistrationBeforeOtherRequests(t *testing.T) {
	registry := newTestRegistry(t)
	session := NewSession(registry, nil)
	link := newFakeLink()
	session.Attach(link)

	_, rpcErr := session.HandleRequest(t.Context(), protocol.MethodUIInput, json.RawMessage(`{}`))
	require.NotNil(t, rpcErr)
	assert.Equal(t, protocol.ErrorCodeInvalidRequest, rpcErr.Code)

	params := testRegisterParams("host-one", "/work/project")
	payload, err := json.Marshal(params)
	require.NoError(t, err)
	result, rpcErr := session.HandleRequest(t.Context(), protocol.MethodRunnerRegister, payload)
	require.Nil(t, rpcErr)
	registration := result.(protocol.RegisterResult)
	assert.NotEmpty(t, registration.RunnerID)

	heartbeatPayload, err := json.Marshal(protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateIdle,
	})
	require.NoError(t, err)
	session.HandleNotification(t.Context(), protocol.MethodRunnerHeartbeat, heartbeatPayload)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
}

func TestFinishedRunsReleaseManifests(t *testing.T) {
	database := dbtest.Open(t, filepath.Join(t.TempDir(), "storage.db"))
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       NewSQLitePersistence(database, "owner-one"),
	})
	require.NoError(t, err)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	storedManifest := func(runID string) runnerpayload.Manifest {
		t.Helper()
		var snapshot string
		require.NoError(t, database.Reader.GetContext(t.Context(), &snapshot,
			`SELECT manifest_json FROM runner_runs WHERE id = ?`, runID))
		var manifest runnerpayload.Manifest
		require.NoError(t, json.Unmarshal([]byte(snapshot), &manifest))
		return manifest
	}

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, registry.CommitConversationAffinity(t.Context(), "conversation-one"))
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	require.NotEmpty(t, run.ManifestJSON, "active runs keep their manifest")
	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	run, ok = registry.Run("run-one")
	require.True(t, ok)
	assert.Empty(t, run.ManifestJSON)
	assert.Equal(t, run.ManifestDigest, storedManifest("run-one").Digest)

	// Shutdown marks active runs lost.
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-two", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, registry.Close())
	run, ok = registry.Run("run-two")
	require.True(t, ok)
	assert.Equal(t, RunStatusLost, run.Status)
	assert.Empty(t, run.ManifestJSON)
	assert.Equal(t, "run-two", storedManifest("run-two").RunID)
}

func TestRegistryRestoresStableIdentityAffinityAndLostRuns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)

	firstPersistence := NewSQLitePersistence(database, "owner-one")
	firstRegistry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       firstPersistence,
	})
	require.NoError(t, err)

	firstLink := newFakeLink()
	registration, err := firstRegistry.Register(testRegisterParams("host-one", "/work/project"), firstLink)
	require.NoError(t, err)
	configureManifestLink(t, firstLink, registration)
	markRunnerReady(t, firstRegistry, registration)
	_, err = firstRegistry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, firstRegistry.CommitConversationAffinity(t.Context(), "conversation-one"))

	// A new handle stands in for the restarted process.
	secondPersistence := NewSQLitePersistence(dbtest.Open(t, dbPath), "owner-one")
	secondRegistry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       secondPersistence,
	})
	require.NoError(t, err)

	restoredRunner, ok := secondRegistry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.False(t, restoredRunner.Connected)
	assert.Equal(t, RunnerStatusOffline, restoredRunner.Status)
	assert.Equal(t, int64(1), restoredRunner.Generation)

	restoredRun, ok := secondRegistry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusLost, restoredRun.Status)
	assert.Contains(t, restoredRun.Error, "server restarted")
	assert.NotEmpty(t, restoredRun.ManifestDigest)
	assert.Empty(t, restoredRun.ManifestJSON, "manifests stay in SQLite")
	// Marking the run lost keeps its stored manifest.
	var durableManifestJSON string
	require.NoError(t, secondPersistence.db.Reader.GetContext(t.Context(), &durableManifestJSON,
		`SELECT manifest_json FROM runner_runs WHERE id = ?`, "run-one"))
	var restoredManifest runnerpayload.Manifest
	require.NoError(t, json.Unmarshal([]byte(durableManifestJSON), &restoredManifest))
	assert.Equal(t, "run-one", restoredManifest.RunID)
	assert.Equal(t, restoredRun.ManifestDigest, restoredManifest.Digest)

	affinity, ok := secondRegistry.RunnerForConversation("conversation-one")
	require.True(t, ok)
	assert.Equal(t, registration.RunnerID, affinity)

	reconnectedLink := newFakeLink()
	reconnected, err := secondRegistry.Register(testRegisterParams("host-one", "/work/project"), reconnectedLink)
	require.NoError(t, err)
	assert.Equal(t, registration.RunnerID, reconnected.RunnerID)
	assert.Equal(t, int64(2), reconnected.Generation)

	require.NoError(t, secondRegistry.Close())
	require.NoError(t, firstRegistry.Close())
}

func TestSQLitePersistenceBoundsRestoredHistoryAndPrunesTerminalOrphans(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)
	persistence := NewSQLitePersistence(database, "owner-one")
	t.Cleanup(func() { _ = persistence.Close() })
	now := time.Date(2026, time.August, 8, 12, 0, 0, 0, time.UTC)
	require.NoError(t, persistence.SaveRunner(t.Context(), Runner{
		ID:        "runner-one",
		Host:      protocol.Host{InstanceID: "host-one"},
		Workspace: protocol.Workspace{Path: "/work/project", Name: "project"},
		Status:    RunnerStatusOffline,
		CreatedAt: now,
		UpdatedAt: now,
	}))
	_, err := persistence.db.Writer.ExecContext(t.Context(), `
		INSERT INTO conversations (id, raw_messages, provider, usage, created_at, updated_at, metadata, tool_results)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, "conversation-one", `[]`, "openai", `{}`, now, now, `{}`, `{}`)
	require.NoError(t, err)
	tx, err := persistence.db.Writer.BeginTxx(t.Context(), nil)
	require.NoError(t, err)
	for i := range defaultLoadedRunHistory + 5 {
		runID := fmt.Sprintf("run-%04d", i)
		require.NoError(t, persistence.saveRun(t.Context(), tx, Run{
			ID:             runID,
			ConversationID: "conversation-one",
			RunnerID:       "runner-one",
			Status:         RunStatusSucceeded,
			CreatedAt:      now.Add(time.Duration(i) * time.Second),
			UpdatedAt:      now.Add(time.Duration(i) * time.Second),
		}))
	}
	require.NoError(t, persistence.saveRun(t.Context(), tx, Run{
		ID:             "orphan-terminal",
		ConversationID: "deleted-conversation",
		RunnerID:       "runner-one",
		Status:         RunStatusFailed,
		CreatedAt:      now.Add(time.Hour),
		UpdatedAt:      now.Add(time.Hour),
	}))
	require.NoError(t, persistence.saveRun(t.Context(), tx, Run{
		ID:             "orphan-active",
		ConversationID: "not-yet-persisted-conversation",
		RunnerID:       "runner-one",
		Status:         RunStatusRunning,
		CreatedAt:      now.Add(2 * time.Hour),
		UpdatedAt:      now.Add(2 * time.Hour),
	}))
	require.NoError(t, tx.Commit())

	state, err := persistence.Load(t.Context())
	require.NoError(t, err)
	require.Len(t, state.Runs, defaultLoadedRunHistory+1)
	loaded := make(map[string]struct{}, len(state.Runs))
	for _, run := range state.Runs {
		loaded[run.ID] = struct{}{}
	}
	assert.NotContains(t, loaded, "run-0000")
	// A callback requirement from a non-cached conversation must still be read
	// from the durable manifest instead of silently disappearing after restart.
	_, err = persistence.db.Writer.ExecContext(t.Context(), `UPDATE runner_runs SET manifest_json = ? WHERE id = ?`,
		`{"sessionExtensionIds":["inline-1"]}`, "run-0000")
	require.NoError(t, err)
	registry, err := New(t.Context(), Options{Persistence: persistence})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	ids, err := registry.RequiredSessionExtensions("conversation-one")
	require.NoError(t, err)
	assert.Equal(t, []string{"inline-1"}, ids)
	assert.Contains(t, loaded, fmt.Sprintf("run-%04d", defaultLoadedRunHistory+4))
	assert.NotContains(t, loaded, "orphan-terminal")
	assert.Contains(t, loaded, "orphan-active")
	var orphanCount int
	require.NoError(t, persistence.db.Writer.GetContext(t.Context(), &orphanCount, "SELECT COUNT(*) FROM runner_runs WHERE id = ?", "orphan-terminal"))
	assert.Zero(t, orphanCount)
	_, err = registry.RemoveRunner(t.Context(), "runner-one", false)
	require.NoError(t, err)
	ids, err = registry.RequiredSessionExtensions("conversation-one")
	require.NoError(t, err)
	assert.Equal(t, []string{"inline-1"}, ids, "removal must preserve requirements outside the restored history cache")
}

func TestRemoveRunnerRequiresOfflineAndClearsConversationAffinity(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)

	_, err = registry.RemoveRunner(t.Context(), registration.RunnerID, false)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrRunnerConnected))

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	registry.Detach(registration.RunnerID, registration.ConnectionID, registration.Generation, nil)

	result, err := registry.RemoveRunner(t.Context(), registration.RunnerID, false)
	require.NoError(t, err)
	assert.Equal(t, RemovalResult{
		RunnerID:                      registration.RunnerID,
		RemovedRuns:                   1,
		RemovedConversationAffinities: 1,
	}, result)
	_, ok := registry.Runner(registration.RunnerID)
	assert.False(t, ok)
	_, ok = registry.Run("run-one")
	assert.False(t, ok)
	_, ok = registry.RunnerForConversation("conversation-one")
	assert.False(t, ok)

	_, err = registry.RemoveRunner(t.Context(), registration.RunnerID, true)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrRunnerNotFound))
}

func TestRemoveRunnerPreservesMovedConversationActiveRun(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)
	conversationStore := conversationsqlite.NewStore(database)
	persistence := NewSQLitePersistence(database, "owner-one")
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, registry.Close()) })

	conversation := conversationtypes.NewConversationRecord("conversation-one")
	conversation.CWD = "/work/project"
	require.NoError(t, conversationStore.Save(t.Context(), conversation))
	firstLink, secondLink := newFakeLink(), newFakeLink()
	first, err := registry.Register(testRegisterParams("host-one", conversation.CWD), firstLink)
	require.NoError(t, err)
	second, err := registry.Register(testRegisterParams("host-two", conversation.CWD), secondLink)
	require.NoError(t, err)
	configureManifestLink(t, firstLink, first)
	configureManifestLink(t, secondLink, second)
	markRunnerReady(t, registry, first)
	markRunnerReady(t, registry, second)

	_, err = registry.OpenRun(t.Context(), first.RunnerID, testRunOpenParams("historical-run", conversation.ID))
	require.NoError(t, err)
	require.NoError(t, registry.CommitConversationAffinity(t.Context(), conversation.ID))
	require.NoError(t, registry.CloseRun(t.Context(), "historical-run", RunStatusSucceeded, nil))
	registry.Detach(first.RunnerID, first.ConnectionID, first.Generation, nil)

	conversation, err = conversationStore.Load(t.Context(), conversation.ID)
	require.NoError(t, err)
	source, found, err := registry.ResolveConversationAffinity(t.Context(), conversation.ID)
	require.NoError(t, err)
	require.True(t, found)
	require.NoError(t, registry.MoveConversation(t.Context(), conversation, source, second.RunnerID, conversation.CWD))
	_, err = registry.OpenRun(t.Context(), second.RunnerID, testRunOpenParams("active-run", conversation.ID))
	require.NoError(t, err)

	result, err := registry.RemoveRunner(t.Context(), first.RunnerID, false)
	require.NoError(t, err)
	assert.Equal(t, 1, result.RemovedRuns)
	assert.Zero(t, result.RemovedConversationAffinities)
	_, found = registry.Run("historical-run")
	assert.False(t, found)
	registry.mu.RLock()
	activeRunID := registry.affinities.activeRun(conversation.ID)
	registry.mu.RUnlock()
	assert.Equal(t, "active-run", activeRunID, "removing a historical runner must not release the moved conversation's active lease")
	active, found := registry.Run("active-run")
	require.True(t, found)
	assert.Equal(t, second.RunnerID, active.RunnerID)
	assert.Equal(t, RunStatusRunning, active.Status)
	affinity, found, err := registry.ResolveConversationAffinity(t.Context(), conversation.ID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, second.RunnerID, affinity.RunnerID)

	_, err = registry.OpenRun(t.Context(), second.RunnerID, testRunOpenParams("competing-run", conversation.ID))
	require.ErrorContains(t, err, "conversation already has active run active-run")
	_, found = registry.Run("competing-run")
	assert.False(t, found)
	runner, found := registry.Runner(second.RunnerID)
	require.True(t, found)
	assert.Equal(t, []string{"active-run"}, runner.ActiveRunIDs)
	require.NoError(t, registry.CloseRun(t.Context(), "active-run", RunStatusSucceeded, nil))
}

func TestRemoveRunnerDeletesDurableState(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)
	conversationStore := conversationsqlite.NewStore(database)
	conversation := conversationtypes.ConversationRecord{
		ID:          "conversation-one",
		CWD:         "/work/project",
		RawMessages: json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"preserve this transcript"}]}]`),
		Provider:    "openai",
		Summary:     "Preserved conversation",
		Metadata: map[string]any{
			conversationtypes.RunnerIDMetadataKey:                 "runner-stale",
			conversationtypes.RunnerEnvironmentProfileMetadataKey: "gpu",
			sessionExtensionIDsMetadataKey:                        []string{"obsolete"},
			"preserve":                                            "metadata",
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	require.NoError(t, conversationStore.Save(t.Context(), conversation))

	firstPersistence := NewSQLitePersistence(database, "owner-one")
	firstRegistry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       firstPersistence,
	})
	require.NoError(t, err)

	link := newFakeLink()
	registration, err := firstRegistry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, firstRegistry, registration)
	_, err = firstRegistry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, firstRegistry.CommitConversationAffinity(t.Context(), "conversation-one"))
	require.NoError(t, firstRegistry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	firstRegistry.Detach(registration.RunnerID, registration.ConnectionID, registration.Generation, nil)
	projectStore := projects.NewStore(database)
	project, err := projectStore.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{
		Name:               "Webshop",
		RunnerID:           registration.RunnerID,
		CWD:                "/work/project",
		Profile:            "work",
		EnvironmentProfile: "gpu",
	}})
	require.NoError(t, err)

	// Later pinned callback requirements override both older manifests and
	// previously preserved metadata; a subsequent failed open has no manifest.
	requiredIDs := []string{"inline-1", "inline-2"}
	for i, snapshot := range []string{string(mustRegistryJSON(t, runnerpayload.Manifest{SessionExtensionIDs: requiredIDs})), ""} {
		require.NoError(t, firstPersistence.SaveRun(t.Context(), Run{
			ID: fmt.Sprintf("later-%d", i), ConversationID: conversation.ID, RunnerID: registration.RunnerID,
			Status: RunStatusFailed, ManifestJSON: snapshot,
			CreatedAt: time.Now().Add(time.Duration(i+1) * time.Second), UpdatedAt: time.Now(),
		}))
	}
	ids, err := firstRegistry.RequiredSessionExtensions(conversation.ID)
	require.NoError(t, err)
	assert.Equal(t, requiredIDs, ids)

	// Failure after metadata preservation must roll back both metadata and
	// deletion, leaving the registry and durable state safe to retry.
	_, err = firstPersistence.db.Writer.ExecContext(t.Context(), `CREATE TRIGGER fail_runner_removal
		BEFORE DELETE ON runner_registrations BEGIN SELECT RAISE(ABORT, 'test removal failure'); END`)
	require.NoError(t, err)
	_, err = firstRegistry.RemoveRunner(t.Context(), registration.RunnerID, false)
	require.ErrorContains(t, err, "test removal failure")
	unchanged, err := conversationStore.Load(t.Context(), conversation.ID)
	require.NoError(t, err)
	assert.Equal(t, []any{"obsolete"}, unchanged.Metadata[sessionExtensionIDsMetadataKey])
	ids, err = firstRegistry.RequiredSessionExtensions(conversation.ID)
	require.NoError(t, err)
	assert.Equal(t, requiredIDs, ids)
	_, err = firstPersistence.db.Writer.ExecContext(t.Context(), `DROP TRIGGER fail_runner_removal`)
	require.NoError(t, err)

	result, err := firstRegistry.RemoveRunner(t.Context(), registration.RunnerID, false)
	require.NoError(t, err)
	assert.Equal(t, 3, result.RemovedRuns)
	assert.Equal(t, 1, result.RemovedConversationAffinities)
	project, err = projectStore.Get(t.Context(), project.ID)
	require.NoError(t, err)
	assert.Equal(t, projects.Settings{Name: "Webshop", Profile: "work"}, project.Settings,
		"a folder and environment profile mean nothing without their runner")
	require.NoError(t, firstRegistry.Close())

	// A new handle stands in for the restarted process.
	secondPersistence := NewSQLitePersistence(dbtest.Open(t, dbPath), "owner-one")
	secondRegistry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       secondPersistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = secondRegistry.Close() })
	assert.Empty(t, secondRegistry.Runners())
	_, ok := secondRegistry.Run("run-one")
	assert.False(t, ok)
	_, ok = secondRegistry.RunnerForConversation("conversation-one")
	assert.False(t, ok)
	loadedConversation, err := conversationStore.Load(t.Context(), "conversation-one")
	require.NoError(t, err)
	assert.Equal(t, string(conversation.RawMessages), string(loadedConversation.RawMessages))
	assert.Equal(t, conversation.Summary, loadedConversation.Summary)
	assert.NotContains(t, loadedConversation.Metadata, conversationtypes.RunnerIDMetadataKey)
	assert.NotContains(t, loadedConversation.Metadata, conversationtypes.RunnerEnvironmentProfileMetadataKey)
	assert.Equal(t, "metadata", loadedConversation.Metadata["preserve"])
	assert.Equal(t, []any{"inline-1", "inline-2"}, loadedConversation.Metadata[sessionExtensionIDsMetadataKey])
	ids, err = secondRegistry.RequiredSessionExtensions(conversation.ID)
	require.NoError(t, err)
	assert.Equal(t, requiredIDs, ids, "callback identities survive removal and restart without run history")
	queryResult, err := conversationStore.Query(t.Context(), conversationtypes.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, queryResult.ConversationSummaries, 1)
	assert.Equal(t, conversation.ID, queryResult.ConversationSummaries[0].ID)
	assert.Equal(t, conversation.Summary, queryResult.ConversationSummaries[0].Summary)
	assert.NotContains(t, queryResult.ConversationSummaries[0].Metadata, conversationtypes.RunnerIDMetadataKey)
	assert.NotContains(t, queryResult.ConversationSummaries[0].Metadata, conversationtypes.RunnerEnvironmentProfileMetadataKey)
	assert.Equal(t, "metadata", queryResult.ConversationSummaries[0].Metadata["preserve"])
	assert.Equal(t, []any{"inline-1", "inline-2"}, queryResult.ConversationSummaries[0].Metadata[sessionExtensionIDsMetadataKey])

	replacementParams := testRegisterParams("replacement-host", "/work/project")
	replacementParams.Capabilities.WorkspaceDiscovery = true
	replacement, err := secondRegistry.Register(replacementParams, newFakeLink())
	require.NoError(t, err)
	markRunnerReady(t, secondRegistry, replacement)
	require.NoError(t, secondRegistry.MoveConversation(t.Context(), loadedConversation, ConversationAffinity{}, replacement.RunnerID, loadedConversation.CWD))
	ids, err = secondRegistry.RequiredSessionExtensions(conversation.ID)
	require.NoError(t, err)
	assert.Equal(t, requiredIDs, ids, "move must not discard preserved callback identities")

	// Ordinary manifest updates, including an explicitly callback-free manifest,
	// remain authoritative rather than reviving stale fallback requirements.
	for i, updatedIDs := range [][]string{{"inline-3"}, {}} {
		require.NoError(t, secondPersistence.SaveRun(t.Context(), Run{
			ID: fmt.Sprintf("replacement-%d", i), ConversationID: conversation.ID, RunnerID: replacement.RunnerID,
			Status: RunStatusSucceeded, ManifestJSON: string(mustRegistryJSON(t, runnerpayload.Manifest{SessionExtensionIDs: updatedIDs})),
			CreatedAt: time.Now().Add(time.Duration(i+1) * time.Second), UpdatedAt: time.Now(),
		}))
		ids, err = secondRegistry.RequiredSessionExtensions(conversation.ID)
		require.NoError(t, err)
		assert.ElementsMatch(t, updatedIDs, ids)
	}
	secondRegistry.Detach(replacement.RunnerID, replacement.ConnectionID, replacement.Generation, nil)
	_, err = secondRegistry.RemoveRunner(t.Context(), replacement.RunnerID, false)
	require.NoError(t, err)
	ids, err = secondRegistry.RequiredSessionExtensions(conversation.ID)
	require.NoError(t, err)
	assert.Empty(t, ids, "removal must replace obsolete fallback requirements with the latest empty list")
}

func TestRemoveRunnerClearsPersistedMetadataWithoutDurableAffinity(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)
	conversationStore := conversationsqlite.NewStore(database)
	persistence := NewSQLitePersistence(database, "owner-one")
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })

	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), newFakeLink())
	require.NoError(t, err)
	registry.Detach(registration.RunnerID, registration.ConnectionID, registration.Generation, nil)
	conversation := conversationtypes.ConversationRecord{
		ID:          "conversation-before-affinity-commit",
		CWD:         "/work/project",
		RawMessages: json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"preserve this transcript"}]}]`),
		Provider:    "openai",
		Summary:     "Preserved before affinity commit",
		Metadata: map[string]any{
			conversationtypes.RunnerIDMetadataKey:                 registration.RunnerID,
			conversationtypes.RunnerEnvironmentProfileMetadataKey: "gpu",
			"preserve": "metadata",
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	require.NoError(t, conversationStore.Save(t.Context(), conversation))

	result, err := registry.RemoveRunner(t.Context(), registration.RunnerID, false)

	require.NoError(t, err)
	assert.Zero(t, result.RemovedConversationAffinities)
	loaded, err := conversationStore.Load(t.Context(), conversation.ID)
	require.NoError(t, err)
	assert.Equal(t, string(conversation.RawMessages), string(loaded.RawMessages))
	assert.NotContains(t, loaded.Metadata, conversationtypes.RunnerIDMetadataKey)
	assert.NotContains(t, loaded.Metadata, conversationtypes.RunnerEnvironmentProfileMetadataKey)
	assert.Equal(t, "metadata", loaded.Metadata["preserve"])
	queryResult, err := conversationStore.Query(t.Context(), conversationtypes.QueryOptions{})
	require.NoError(t, err)
	require.Len(t, queryResult.ConversationSummaries, 1)
	assert.NotContains(t, queryResult.ConversationSummaries[0].Metadata, conversationtypes.RunnerIDMetadataKey)
	assert.NotContains(t, queryResult.ConversationSummaries[0].Metadata, conversationtypes.RunnerEnvironmentProfileMetadataKey)
}

func TestRemoveRunnerClearsAffinityWithoutConversationRecord(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)

	persistence := NewSQLitePersistence(database, "owner-one")
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })

	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), newFakeLink())
	require.NoError(t, err)
	require.NoError(t, registry.BindConversation(t.Context(), "conversation-one", registration.RunnerID))
	registry.Detach(registration.RunnerID, registration.ConnectionID, registration.Generation, nil)

	result, err := registry.RemoveRunner(t.Context(), registration.RunnerID, false)
	require.NoError(t, err)
	assert.Equal(t, 1, result.RemovedConversationAffinities)
	_, ok := registry.RunnerForConversation("conversation-one")
	assert.False(t, ok)
}

func TestRegisterExposesIncompatibleRunner(t *testing.T) {
	registry := newTestRegistry(t)
	params := testRegisterParams("host-one", "/work/project")
	params.ProtocolVersions = []int{protocol.Version + 1}
	params.Capabilities.WorkspaceMessageHistory = true

	_, err := registry.Register(params, newFakeLink())
	require.ErrorContains(t, err, "does not support protocol version")

	runners := registry.Runners()
	require.Len(t, runners, 1)
	assert.Equal(t, RunnerStatusIncompatible, runners[0].Status)
	assert.False(t, runners[0].Connected)
	assert.True(t, runners[0].WorkspaceMessageHistory)
	assert.Contains(t, runners[0].CompatibilityError, "does not support protocol version")
}

func TestCloseRunOutcomeTransport(t *testing.T) {
	for _, test := range []struct {
		name             string
		storedError      string
		successWithError bool
	}{
		{name: "deadline"},
		{name: "stored failure", storedError: "extension failed"},
		{name: "success overrides error", successWithError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			registry := newTestRegistry(t)
			link := newFakeLink()
			registration, err := registry.Register(testRegisterParams("host", "/work/project"), link)
			require.NoError(t, err)
			configureManifestLink(t, link, registration)
			markRunnerReady(t, registry, registration)
			_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run", "conversation"))
			require.NoError(t, err)
			outcome := llmtypes.NewAgentRunOutcome(context.DeadlineExceeded, "")
			want := outcome
			if test.storedError != "" {
				require.NoError(t, registry.EnvironmentError(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.EnvironmentErrorParams{
					RunID: "run", Message: test.storedError,
				}))
				want = llmtypes.AgentRunOutcome{Status: "failed", Reason: "error", Error: test.storedError}
			} else if test.successWithError {
				want = llmtypes.NewAgentRunOutcome(nil, "")
			}
			var received *llmtypes.AgentRunOutcome
			link.mu.Lock()
			link.call = func(_ context.Context, method string, params, _ any) error {
				assert.Equal(t, protocol.MethodRunClose, method)
				var wire protocol.RunCloseParams
				require.NoError(t, json.Unmarshal(mustRegistryJSON(t, params), &wire))
				assert.Equal(t, "run", wire.RunID)
				received = wire.Outcome
				return nil
			}
			link.mu.Unlock()
			if test.successWithError {
				require.NoError(t, registry.CloseRun(t.Context(), "run", RunStatusSucceeded, errors.New("shortcut failed")))
			} else {
				require.NoError(t, registry.CloseRunWithOutcome(t.Context(), "run", outcome))
			}
			require.NotNil(t, received)
			assert.Equal(t, want, *received)
			run, ok := registry.Run("run")
			require.True(t, ok)
			assert.Equal(t, RunStatus(want.Status), run.Status)
			assert.Equal(t, want.Error, run.Error)
		})
	}
}

func TestCancelEnvironmentErrorAndConversationAffinity(t *testing.T) {
	registry := newTestRegistry(t)
	var failedConversation string
	registry.SetEnvironmentErrorHandler(func(conversationID string) {
		failedConversation = conversationID
	})
	firstLink := newFakeLink()
	first, err := registry.Register(testRegisterParams("host-one", "/work/one"), firstLink)
	require.NoError(t, err)
	configureManifestLink(t, firstLink, first)
	markRunnerReady(t, registry, first)
	second, err := registry.Register(testRegisterParams("host-two", "/work/two"), newFakeLink())
	require.NoError(t, err)

	require.ErrorContains(t, registry.BindConversation(t.Context(), "", first.RunnerID), "conversation ID")
	require.ErrorContains(t, registry.BindConversation(t.Context(), "conversation-one", ""), "runner id")
	require.ErrorContains(t, registry.BindConversation(t.Context(), "conversation-one", "missing"), "runner not found")
	require.NoError(t, registry.BindConversation(t.Context(), "conversation-one", first.RunnerID))
	require.NoError(t, registry.BindConversation(t.Context(), "conversation-one", first.RunnerID))
	require.ErrorContains(t, registry.BindConversation(t.Context(), "conversation-one", second.RunnerID), "bound to runner")
	affinity, ok := registry.RunnerForConversation(" conversation-one ")
	require.True(t, ok)
	assert.Equal(t, first.RunnerID, affinity)

	_, err = registry.OpenRun(t.Context(), first.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, registry.EnvironmentError(first.RunnerID, first.ConnectionID, first.Generation, protocol.EnvironmentErrorParams{
		RunID: "run-one", Message: "extension failed",
	}))
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusFailed, run.Status)
	assert.Equal(t, "extension failed", run.Error)
	assert.Equal(t, "conversation-one", failedConversation)
	require.ErrorContains(t, registry.EnvironmentError(first.RunnerID, first.ConnectionID, first.Generation, protocol.EnvironmentErrorParams{
		RunID: "another-run", Message: "stale",
	}), "another run")
	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusFailed, errors.New("extension failed")))
	run, ok = registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusFailed, run.Status)
	assert.Equal(t, "extension failed", run.Error)

	_, err = registry.OpenRun(t.Context(), first.RunnerID, testRunOpenParams("run-two", "conversation-one"))
	require.NoError(t, err)
	require.NoError(t, registry.CancelRun(t.Context(), "run-two", "user stopped"))
	run, ok = registry.Run("run-two")
	require.True(t, ok)
	assert.Equal(t, RunStatusCanceled, run.Status)
	require.NoError(t, registry.CloseRun(t.Context(), "run-two", RunStatusCanceled, context.Canceled))
	require.ErrorContains(t, registry.CancelRun(t.Context(), "missing", "no run"), "not found")
	require.ErrorContains(t, registry.CloseRun(t.Context(), "missing", RunStatus("invalid"), nil), "invalid terminal")
}

func TestOpenRunClosesLeaseWhenEnvironmentFailsBeforeRunningCommit(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)
	var methods []string
	link.mu.Lock()
	link.call = func(_ context.Context, method string, params any, result any) error {
		methods = append(methods, method)
		switch method {
		case protocol.MethodRunOpen:
			request := params.(protocol.RunOpenParams)
			manifest := runnerpayload.Manifest{
				ProtocolVersion:  protocol.Version,
				RunnerID:         registration.RunnerID,
				RunID:            request.RunID,
				Generation:       registration.Generation,
				WorkingDirectory: "/work/project",
			}
			digest, digestErr := runnerpayload.ComputeManifestDigest(manifest)
			require.NoError(t, digestErr)
			manifest.Digest = digest
			*result.(*runnerpayload.Manifest) = manifest
			require.NoError(t, registry.EnvironmentError(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.EnvironmentErrorParams{
				RunID: request.RunID, Message: "extension failed during open",
			}))
		case protocol.MethodRunClose:
			return nil
		default:
			return fmt.Errorf("unexpected method %s", method)
		}
		return nil
	}
	link.mu.Unlock()

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.ErrorContains(t, err, "run failed while opening")
	require.ErrorContains(t, err, "extension failed during open")
	assert.Equal(t, []string{protocol.MethodRunOpen, protocol.MethodRunClose}, methods)
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusFailed, run.Status)
	assert.Equal(t, "extension failed during open", run.Error)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.Empty(t, runner.ActiveRunID)
}

func TestCloseRunTreatsMissingRemoteLeaseAsAlreadyClosed(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	link.mu.Lock()
	link.call = func(_ context.Context, method string, _ any, _ any) error {
		if method == protocol.MethodRunClose {
			return &protocol.RPCError{
				Code:    protocol.ErrorCodeStale,
				Message: "runner has no active run",
				Data:    protocol.RPCErrorData{Reason: protocol.ErrorReasonRunNotActive},
			}
		}
		return fmt.Errorf("unexpected method %s", method)
	}
	link.mu.Unlock()

	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusSucceeded, run.Status)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.Empty(t, runner.ActiveRunID)
}

func TestOpenRunFailureReleasesRunnerCapacity(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)
	link.mu.Lock()
	link.call = func(_ context.Context, method string, _ any, _ any) error {
		if method == protocol.MethodRunOpen {
			return errors.New("runner open failed")
		}
		return nil
	}
	link.mu.Unlock()

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.ErrorContains(t, err, "runner open failed")
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusFailed, run.Status)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.Empty(t, runner.ActiveRunID)

	_, err = registry.OpenRun(t.Context(), "missing", testRunOpenParams("run-two", "conversation-two"))
	require.ErrorContains(t, err, "runner not found")

	offlineLink := newFakeLink()
	offline, err := registry.Register(testRegisterParams("host-two", "/work/offline"), offlineLink)
	require.NoError(t, err)
	registry.Detach(offline.RunnerID, offline.ConnectionID, offline.Generation, nil)
	_, err = registry.OpenRun(t.Context(), offline.RunnerID, testRunOpenParams("run-three", "conversation-three"))
	require.ErrorContains(t, err, "offline")

	notReady, err := registry.Register(testRegisterParams("host-three", "/work/not-ready"), newFakeLink())
	require.NoError(t, err)
	_, err = registry.OpenRun(t.Context(), notReady.RunnerID, testRunOpenParams("run-four", "conversation-four"))
	require.ErrorContains(t, err, "initial heartbeat")
}

func TestOpenRunReconcilesAmbiguousTransportFailure(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)
	var methods []string
	link.mu.Lock()
	link.call = func(_ context.Context, method string, _ any, _ any) error {
		methods = append(methods, method)
		if method == protocol.MethodRunOpen {
			return protocol.ErrPeerClosed
		}
		return nil
	}
	link.mu.Unlock()

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.ErrorIs(t, err, protocol.ErrPeerClosed)
	assert.Equal(t, []string{protocol.MethodRunOpen, protocol.MethodRunClose}, methods)
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusFailed, run.Status)
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	assert.False(t, link.isClosed())
}

func TestOpenRunCleanupFailureDoesNotCloseSharedConnection(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-healthy", "conversation-healthy"))
	require.NoError(t, err)
	link.mu.Lock()
	previousCall := link.call
	link.call = func(ctx context.Context, method string, params any, result any) error {
		switch method {
		case protocol.MethodRunOpen:
			if params.(protocol.RunOpenParams).RunID == "run-failing" {
				return protocol.ErrPeerClosed
			}
		case protocol.MethodRunClose:
			if params.(protocol.RunCloseParams).RunID == "run-failing" {
				return protocol.ErrPeerClosed
			}
		}
		return previousCall(ctx, method, params, result)
	}
	link.mu.Unlock()

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-failing", "conversation-failing"))
	require.ErrorContains(t, err, "open state is uncertain")
	run, ok := registry.Run("run-failing")
	require.True(t, ok)
	assert.Equal(t, RunStatusLost, run.Status)
	assert.Contains(t, run.Error, "cleanup was not confirmed")
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.True(t, runner.Connected)
	assert.Equal(t, RunnerStatusBusy, runner.Status)
	assert.Equal(t, []string{"run-healthy"}, runner.ActiveRunIDs)
	healthy, ok := registry.Run("run-healthy")
	require.True(t, ok)
	assert.Equal(t, RunStatusRunning, healthy.Status)
	assert.False(t, link.isClosed())
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-replacement", "conversation-failing"))
	require.NoError(t, err)
	require.NoError(t, registry.CloseRun(t.Context(), "run-replacement", RunStatusSucceeded, nil))
	require.NoError(t, registry.CloseRun(t.Context(), "run-healthy", RunStatusSucceeded, nil))
}

func TestOpenRunRPCRejectionDoesNotAttemptCleanup(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)
	var methods []string
	link.mu.Lock()
	link.call = func(_ context.Context, method string, _ any, _ any) error {
		methods = append(methods, method)
		return &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: "open rejected"}
	}
	link.mu.Unlock()

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.ErrorContains(t, err, "open rejected")
	assert.Equal(t, []string{protocol.MethodRunOpen}, methods)
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusFailed, run.Status)
	assert.False(t, link.isClosed())
}

func TestPendingAffinityCanBeReleasedWhenFirstRunCreatesNoConversation(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	markRunnerReady(t, registry, registration)
	link.mu.Lock()
	link.call = func(context.Context, string, any, any) error {
		return &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: "open rejected"}
	}
	link.mu.Unlock()

	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.Error(t, err)
	_, ok := registry.RunnerForConversation("conversation-one")
	require.True(t, ok)
	assert.True(t, registry.ReleasePendingConversationAffinity("conversation-one"))
	_, ok = registry.RunnerForConversation("conversation-one")
	assert.False(t, ok)
	assert.False(t, registry.ReleasePendingConversationAffinity("conversation-one"))
}

func TestOpenRunDoesNotReserveAffinityBeforeRunnerAvailability(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	registry.Detach(registration.RunnerID, registration.ConnectionID, registration.Generation, nil)

	params := testRunOpenParams("run-one", "conversation-one")
	params.Agent.EnvironmentProfile = "runner-work"
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, params)
	require.ErrorContains(t, err, "offline")

	params.RunID = "run-two"
	params.Agent.EnvironmentProfile = "runner-ci"
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, params)
	require.ErrorContains(t, err, "offline")
	_, ok := registry.RunnerForConversation("conversation-one")
	assert.False(t, ok)
}

func TestResolveConversationAffinityObservesExternalDeletion(t *testing.T) {
	persistence := &testPersistence{}
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
		Persistence:       persistence,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), newFakeLink())
	require.NoError(t, err)
	require.NoError(t, registry.BindConversationWithEnvironmentProfile(t.Context(), "conversation-one", registration.RunnerID, "runner-work"))

	affinity, ok, err := registry.ResolveConversationAffinity(t.Context(), "conversation-one")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, ConversationAffinity{RunnerID: registration.RunnerID, EnvironmentProfile: "runner-work"}, affinity)

	delete(persistence.state.Affinities, "conversation-one")
	_, ok, err = registry.ResolveConversationAffinity(t.Context(), "conversation-one")
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok = registry.RunnerForConversation("conversation-one")
	assert.False(t, ok)
}

func TestRegistryCallRunRoutesOnlyToActiveRunAndForgetsAffinity(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), link)
	require.NoError(t, err)
	configureManifestLink(t, link, registration)
	markRunnerReady(t, registry, registration)
	_, err = registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)

	link.mu.Lock()
	previousCall := link.call
	link.call = func(ctx context.Context, method string, params any, result any) error {
		if method == "runner.custom" {
			assert.Equal(t, runnerpayload.CommandExecuteParams{RunID: "run-one", Message: "/custom"}, params)
			(*result.(*map[string]bool))["ok"] = true
			return nil
		}
		return previousCall(ctx, method, params, result)
	}
	link.mu.Unlock()
	result := map[string]bool{}
	require.NoError(t, registry.CallRun(t.Context(), "run-one", "runner.custom", runnerpayload.CommandExecuteParams{RunID: "run-one", Message: "/custom"}, &result))
	assert.True(t, result["ok"])
	// Without a known revision a call would be rejected as stale by every
	// reload-capable run, so unknown payload types fail with a clear error.
	for _, params := range []any{map[string]string{"key": "value"}, &runnerpayload.CommandExecuteParams{RunID: "run-one"}, nil} {
		err := registry.CallRun(t.Context(), "run-one", "runner.custom", params, nil)
		require.ErrorContains(t, err, "environment-scoped payload")
		assert.ErrorContains(t, err, fmt.Sprintf("%T", params))
	}

	require.NoError(t, registry.CloseRun(t.Context(), "run-one", RunStatusSucceeded, nil))
	require.ErrorContains(t, registry.CallRun(t.Context(), "run-one", "runner.custom", runnerpayload.CommandExecuteParams{RunID: "run-one"}, nil), "not active")

	require.NoError(t, registry.BindConversation(t.Context(), "conversation-forget", registration.RunnerID))
	_, found := registry.RunnerForConversation("conversation-forget")
	require.True(t, found)
	registry.ForgetConversation("conversation-forget")
	_, found = registry.RunnerForConversation("conversation-forget")
	assert.False(t, found)
	registry.ForgetConversation(" ")
	(*Registry)(nil).ForgetConversation("conversation")
}

func TestConversationAffinityProfileLock(t *testing.T) {
	registry := newTestRegistry(t)
	registration, err := registry.Register(testRegisterParams("host-one", "/work/project"), newFakeLink())
	require.NoError(t, err)
	require.NoError(t, registry.BindConversationWithEnvironmentProfile(t.Context(), "conversation-one", registration.RunnerID, "default"))
	err = registry.BindConversationWithEnvironmentProfile(t.Context(), "conversation-one", registration.RunnerID, "gpu")
	require.ErrorContains(t, err, `locked to "default"`)
	require.ErrorContains(t, err, `resume with "gpu"`)
}

func TestSQLitePersistenceReadsConversationAffinity(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "storage.db")
	database := dbtest.Open(t, dbPath)

	persistence := NewSQLitePersistence(database, "owner-one")
	now := time.Date(2026, time.August, 8, 12, 0, 0, 0, time.UTC)
	require.NoError(t, persistence.SaveRunner(t.Context(), Runner{
		ID:        "runner-one",
		Host:      protocol.Host{InstanceID: "host-one"},
		Workspace: protocol.Workspace{Path: "/work/project", Name: "project"},
		Status:    RunnerStatusOffline,
		CreatedAt: now,
		UpdatedAt: now,
	}))
	require.NoError(t, persistence.BindConversation(t.Context(), "conversation-one", "runner-one", "gpu", now))

	affinity, found, err := persistence.ConversationAffinity(t.Context(), " conversation-one ")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, ConversationAffinity{RunnerID: "runner-one", EnvironmentProfile: "gpu"}, affinity)
	_, found, err = persistence.ConversationAffinity(t.Context(), "missing")
	require.NoError(t, err)
	assert.False(t, found)

	require.NoError(t, persistence.Close())
	_, _, err = persistence.ConversationAffinity(t.Context(), "conversation-one")
	require.ErrorContains(t, err, "runner persistence is closed")
	_, _, err = (*SQLitePersistence)(nil).ConversationAffinity(t.Context(), "conversation-one")
	require.ErrorContains(t, err, "runner persistence is closed")
}

func TestValidateManifestRejectsInvalidRunnerContracts(t *testing.T) {
	params := testRunOpenParams("run-one", "conversation-one")
	params.ReservedToolNames = []string{"reserved_tool"}
	base := runnerpayload.Manifest{
		ProtocolVersion:  protocol.Version,
		RunnerID:         "runner-one",
		RunID:            params.RunID,
		Generation:       2,
		WorkingDirectory: "/work/project",
		Tools: []runnerpayload.ToolDefinition{{
			Name: "bash", Placement: "environment", InputSchema: map[string]any{"type": "object"},
		}},
	}
	withDigest := func(manifest runnerpayload.Manifest) runnerpayload.Manifest {
		digest, err := runnerpayload.ComputeManifestDigest(manifest)
		require.NoError(t, err)
		manifest.Digest = digest
		return manifest
	}
	require.NoError(t, validateManifest(withDigest(base), "runner-one", params, 2))

	tests := []struct {
		name      string
		manifest  runnerpayload.Manifest
		wantError string
	}{
		{name: "protocol", manifest: func() runnerpayload.Manifest { value := base; value.ProtocolVersion++; return withDigest(value) }(), wantError: "protocol version"},
		{name: "identity", manifest: func() runnerpayload.Manifest { value := base; value.RunnerID = "other"; return withDigest(value) }(), wantError: "identity"},
		{name: "working directory", manifest: func() runnerpayload.Manifest { value := base; value.WorkingDirectory = ""; return withDigest(value) }(), wantError: "working directory"},
		{name: "expected working directory", manifest: withDigest(base), wantError: "does not match expected"},
		{name: "unnamed tool", manifest: func() runnerpayload.Manifest {
			value := base
			value.Tools = []runnerpayload.ToolDefinition{{Placement: "environment"}}
			return withDigest(value)
		}(), wantError: "without a name"},
		{name: "reserved collision", manifest: func() runnerpayload.Manifest {
			value := base
			value.Tools = []runnerpayload.ToolDefinition{{Name: "reserved_tool", Placement: "environment"}}
			return withDigest(value)
		}(), wantError: "reserved"},
		{name: "placement", manifest: func() runnerpayload.Manifest {
			value := base
			value.Tools = []runnerpayload.ToolDefinition{{Name: "bash", Placement: "control_plane"}}
			return withDigest(value)
		}(), wantError: "invalid placement"},
		{name: "duplicate", manifest: func() runnerpayload.Manifest {
			value := base
			value.Tools = append(value.Tools, value.Tools[0])
			return withDigest(value)
		}(), wantError: "duplicate tool"},
		{name: "system platform", manifest: func() runnerpayload.Manifest {
			value := base
			value.Config.SystemInformation = &llmtypes.SystemInformation{OSVersion: "macOS 26.0", Date: "2026-08-09"}
			return withDigest(value)
		}(), wantError: "missing its platform"},
		{name: "system OS version", manifest: func() runnerpayload.Manifest {
			value := base
			value.Config.SystemInformation = &llmtypes.SystemInformation{Platform: "darwin", Date: "2026-08-09"}
			return withDigest(value)
		}(), wantError: "missing its OS version"},
		{name: "system date", manifest: func() runnerpayload.Manifest {
			value := base
			value.Config.SystemInformation = &llmtypes.SystemInformation{Platform: "darwin", OSVersion: "macOS 26.0", Date: "not-a-date"}
			return withDigest(value)
		}(), wantError: "invalid date"},
		{name: "missing digest", manifest: base, wantError: "digest is required"},
		{name: "wrong digest", manifest: func() runnerpayload.Manifest { value := base; value.Digest = "sha256:wrong"; return value }(), wantError: "does not match"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			testParams := params
			if test.name == "expected working directory" {
				testParams.ExpectedCWD = "/work/other"
			}
			require.ErrorContains(t, validateManifest(test.manifest, "runner-one", testParams, 2), test.wantError)
		})
	}

	id, err := randomID("runner")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(id, "runner_"))
	assert.Empty(t, errorString(nil))
	assert.Equal(t, "failure", errorString(errors.New("failure")))
}

func TestSessionRoutesUIAndRunnerNotifications(t *testing.T) {
	registry := newTestRegistry(t)
	link := newFakeLink()
	router := &fakeUIRequestRouter{}
	session := NewSession(registry, router)
	session.Attach(link)
	params := testRegisterParams("host-one", "/work/project")
	registrationValue, rpcErr := session.HandleRequest(t.Context(), protocol.MethodRunnerRegister, mustRegistryJSON(t, params))
	require.Nil(t, rpcErr)
	registration := registrationValue.(protocol.RegisterResult)

	_, rpcErr = session.HandleRequest(t.Context(), protocol.MethodRunnerRegister, mustRegistryJSON(t, params))
	require.NotNil(t, rpcErr)
	assert.Equal(t, protocol.ErrorCodeInvalidRequest, rpcErr.Code)
	for _, method := range []string{
		protocol.MethodUIInput,
		protocol.MethodUIConfirm,
		protocol.MethodUISelect,
		protocol.MethodUINotify,
		protocol.MethodUIWidgetSet,
		protocol.MethodUIWidgetFrame,
		protocol.MethodUIWidgetRemove,
		protocol.MethodUITranscriptAppend,
		protocol.MethodUISurfaceOpen,
		protocol.MethodUISurfaceFrame,
		protocol.MethodUISurfaceClose,
	} {
		result, rpcErr := session.HandleRequest(t.Context(), method, json.RawMessage(`{"runId":"run-one"}`))
		require.Nil(t, rpcErr)
		assert.Equal(t, map[string]bool{"ok": true}, result)
		assert.Equal(t, UIRequestIdentity{
			RunnerID:     registration.RunnerID,
			ConnectionID: registration.ConnectionID,
			Generation:   registration.Generation,
		}, router.identity)
		assert.Equal(t, method, router.method)
	}
	_, rpcErr = session.HandleRequest(t.Context(), "runner.unknown", json.RawMessage(`{}`))
	require.NotNil(t, rpcErr)
	assert.Equal(t, protocol.ErrorCodeMethodNotFound, rpcErr.Code)

	session.HandleNotification(t.Context(), protocol.MethodRunnerHeartbeat, mustRegistryJSON(t, protocol.HeartbeatParams{
		RunnerID: registration.RunnerID, Generation: registration.Generation, State: protocol.RunnerStateIdle, ManifestDigest: "sha256:one",
	}))
	runner, ok := registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.Equal(t, RunnerStatusIdle, runner.Status)
	session.HandleNotification(t.Context(), protocol.MethodRunnerManifestChanged, mustRegistryJSON(t, protocol.ManifestChangedParams{
		RunnerID: registration.RunnerID, Generation: registration.Generation, ManifestDigest: "sha256:two",
	}))
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.True(t, runner.ManifestChanged)

	configureManifestLink(t, link, registration)
	_, err := registry.OpenRun(t.Context(), registration.RunnerID, testRunOpenParams("run-one", "conversation-one"))
	require.NoError(t, err)
	session.HandleNotification(t.Context(), protocol.MethodRunEnvironmentError, mustRegistryJSON(t, protocol.EnvironmentErrorParams{
		RunID: "run-one", Message: "runner extension failed",
	}))
	run, ok := registry.Run("run-one")
	require.True(t, ok)
	assert.Equal(t, RunStatusFailed, run.Status)
	session.HandleNotification(t.Context(), protocol.MethodToolUpdate, mustRegistryJSON(t, runnerpayload.ToolUpdateParams{
		RunID: "run-one", ToolCallID: "tool-one", Sequence: 1,
	}))
	session.HandleNotification(t.Context(), protocol.MethodToolUpdate, json.RawMessage(`not-json`))
	session.HandleNotification(t.Context(), protocol.MethodRunnerGoodbye, json.RawMessage(`{}`))
	runner, ok = registry.Runner(registration.RunnerID)
	require.True(t, ok)
	assert.False(t, runner.Connected)
	session.Detach(errors.New("already detached"))
}

func TestSessionValidationAndRPCErrorMapping(t *testing.T) {
	session := NewSession(nil, nil)
	_, rpcErr := session.HandleRequest(t.Context(), protocol.MethodRunnerRegister, json.RawMessage(`{}`))
	require.NotNil(t, rpcErr)
	assert.Equal(t, protocol.ErrorCodeInternal, rpcErr.Code)

	registry := newTestRegistry(t)
	invalidSession := NewSession(registry, nil)
	invalidSession.Attach(newFakeLink())
	_, rpcErr = invalidSession.HandleRequest(t.Context(), protocol.MethodRunnerRegister, json.RawMessage(`not-json`))
	require.NotNil(t, rpcErr)
	assert.Equal(t, protocol.ErrorCodeInvalidParams, rpcErr.Code)

	withoutUI := NewSession(registry, nil)
	withoutUI.Attach(newFakeLink())
	value, rpcErr := withoutUI.HandleRequest(t.Context(), protocol.MethodRunnerRegister, mustRegistryJSON(t, testRegisterParams("host-two", "/work/two")))
	require.Nil(t, rpcErr)
	assert.NotNil(t, value)
	_, rpcErr = withoutUI.HandleRequest(t.Context(), protocol.MethodUIInput, json.RawMessage(`{}`))
	require.NotNil(t, rpcErr)
	assert.Equal(t, protocol.ErrorCodeUnavailable, rpcErr.Code)

	assert.Nil(t, rpcErrorFor(nil))
	assert.Equal(t, protocol.ErrorCodeBusy, rpcErrorFor(errors.New("runner is busy")).Code)
	assert.Equal(t, protocol.ErrorCodeStale, rpcErrorFor(errors.New("stale generation")).Code)
	assert.Equal(t, protocol.ErrorCodeConflict, rpcErrorFor(errors.New("already registered")).Code)
	assert.Equal(t, protocol.ErrorCodeInvalidParams, rpcErrorFor(errors.New("invalid input")).Code)
	assert.False(t, isUIRequest("runner.unknown"))
}

func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	registry, err := New(t.Context(), Options{
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  2 * time.Hour,
		NewID:             sequentialIDs(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = registry.Close() })
	return registry
}

func sequentialIDs() func(string) (string, error) {
	var mu sync.Mutex
	count := 0
	return func(prefix string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		count++
		return fmt.Sprintf("%s-%d", prefix, count), nil
	}
}

func testRegisterParams(hostInstanceID, workspace string) protocol.RegisterParams {
	return protocol.RegisterParams{
		ProtocolVersions: []int{protocol.Version},
		Capabilities:     protocol.RunnerCapabilities{},
		Host: protocol.Host{
			InstanceID: hostInstanceID,
			Hostname:   "host",
			OS:         "linux",
			Arch:       "amd64",
		},
		Workspace: protocol.Workspace{Path: workspace, Name: "project"},
	}
}

func testEnrollmentStartRequest(t *testing.T, hostInstanceID, workspace string) protocol.EnrollmentStartRequest {
	t.Helper()
	privateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x42}, ed25519.SeedSize))
	publicKey := privateKey.Public().(ed25519.PublicKey)
	encodedPublicKey, err := protocol.EncodePublicKey(publicKey)
	require.NoError(t, err)
	fingerprint, err := protocol.CredentialFingerprint(publicKey)
	require.NoError(t, err)
	return protocol.EnrollmentStartRequest{
		ProtocolVersions: []int{protocol.Version},
		PublicKey:        encodedPublicKey,
		Fingerprint:      fingerprint,
		Host: protocol.Host{
			InstanceID: hostInstanceID,
			Hostname:   "host",
			OS:         "linux",
			Arch:       "amd64",
		},
		Workspace:      protocol.Workspace{Path: workspace, Name: "project"},
		KodeletVersion: "v-test",
	}
}

func testRunOpenParams(runID, conversationID string) protocol.RunOpenParams {
	return protocol.RunOpenParams{
		RunID:          runID,
		ConversationID: conversationID,
	}
}

func configureManifestLink(t *testing.T, link *fakeLink, registration protocol.RegisterResult) {
	t.Helper()
	link.mu.Lock()
	defer link.mu.Unlock()
	link.call = func(_ context.Context, method string, params any, result any) error {
		switch method {
		case protocol.MethodRunOpen:
			request := params.(protocol.RunOpenParams)
			manifest := runnerpayload.Manifest{
				ProtocolVersion:  protocol.Version,
				RunnerID:         registration.RunnerID,
				RunID:            request.RunID,
				Generation:       registration.Generation,
				WorkingDirectory: "/work/project",
				Tools: []runnerpayload.ToolDefinition{{
					Name:        "bash",
					Description: "execute commands",
					InputSchema: map[string]any{"type": "object"},
					Placement:   "environment",
				}},
			}
			if request.EnvironmentReload {
				manifest.EnvironmentRevision = 1
				manifest.Capabilities.EnvironmentReload = true
			}
			digest, err := runnerpayload.ComputeManifestDigest(manifest)
			require.NoError(t, err)
			manifest.Digest = digest
			*result.(*runnerpayload.Manifest) = manifest
		case protocol.MethodRunClose, protocol.MethodRunCancel:
			return nil
		default:
			return fmt.Errorf("unexpected method %s", method)
		}
		return nil
	}
}

func markRunnerReady(t *testing.T, registry *Registry, registration protocol.RegisterResult) {
	t.Helper()
	require.NoError(t, registry.Heartbeat(registration.RunnerID, registration.ConnectionID, registration.Generation, protocol.HeartbeatParams{
		RunnerID:   registration.RunnerID,
		Generation: registration.Generation,
		State:      protocol.RunnerStateIdle,
	}))
}

func mustRegistryJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(value)
	require.NoError(t, err)
	return payload
}

// Package registry owns live runner registrations and run-lease coordination
// in the control plane.
package registry

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	conversationmeta "github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/telemetry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

const (
	defaultHeartbeatInterval = 15 * time.Second
	defaultHeartbeatTimeout  = 45 * time.Second
	defaultRunLeaseGrace     = 10 * time.Second
	openingCleanupTimeout    = 10 * time.Second
	missingRunHeartbeatLimit = 3
)

var (
	// ErrRunnerNotFound indicates that a stable runner registration does not exist.
	ErrRunnerNotFound = errors.New("runner not found")
	// ErrRunnerConnected indicates that a live runner must be stopped before removal.
	ErrRunnerConnected = errors.New("runner is connected")
	// ErrRunnerActiveRun indicates inconsistent state that still references an active run.
	ErrRunnerActiveRun = errors.New("runner has an active run")
	// ErrRunnerCapabilityUnsupported indicates that the connected generation cannot serve a requested workspace method.
	ErrRunnerCapabilityUnsupported = errors.New("runner capability is not supported")
)

// Link is the live symmetric RPC connection retained for one runner generation.
type Link interface {
	Call(ctx context.Context, method string, params any, result any) error
	CallTracked(ctx context.Context, method string, params any, result any, onRequestID func(string)) error
	Notify(ctx context.Context, method string, params any) error
	Close() error
	Done() <-chan struct{}
	Err() error
}

// RegistrationAuthMode identifies how a runner connection authenticated before registration.
type RegistrationAuthMode string

const (
	// RegistrationAuthLegacy covers the shared runner token and explicitly unauthenticated compatibility modes.
	RegistrationAuthLegacy RegistrationAuthMode = "legacy"
	// RegistrationAuthKey covers a device-enrolled runner that proved possession of its private key.
	RegistrationAuthKey RegistrationAuthMode = "key"
)

// RegistrationPrincipal is the authenticated identity attached to one runner WebSocket connection.
type RegistrationPrincipal struct {
	Mode           RegistrationAuthMode
	CredentialID   string
	RunnerID       string
	HostInstanceID string
	WorkspacePath  string
}

// CredentialAuthorizer validates active key bindings for the runner registry.
type CredentialAuthorizer interface {
	RunnerCredentialActive(ctx context.Context, credentialID, runnerID, hostInstanceID, workspacePath string) (bool, error)
}

// RunnerStatus is the scheduler-facing state of a runner registration.
type RunnerStatus string

const (
	RunnerStatusOffline      RunnerStatus = "offline"
	RunnerStatusConnecting   RunnerStatus = "connecting"
	RunnerStatusIdle         RunnerStatus = "idle"
	RunnerStatusBusy         RunnerStatus = "busy"
	RunnerStatusError        RunnerStatus = "error"
	RunnerStatusIncompatible RunnerStatus = "incompatible"
)

// RunStatus is retained as an API alias for the shared runner lease status.
type RunStatus = protocol.RunStatus

const (
	RunStatusOpening   = protocol.RunStatusOpening
	RunStatusRunning   = protocol.RunStatusRunning
	RunStatusSucceeded = protocol.RunStatusSucceeded
	RunStatusFailed    = protocol.RunStatusFailed
	RunStatusCanceled  = protocol.RunStatusCanceled
	RunStatusLost      = protocol.RunStatusLost
)

// Runner is a safe snapshot of one stable runner registration.
type Runner struct {
	ID                      string             `json:"id"`
	DisplayName             string             `json:"displayName,omitempty"`
	Host                    protocol.Host      `json:"host"`
	Workspace               protocol.Workspace `json:"workspace"`
	KodeletVersion          string             `json:"kodeletVersion"`
	ManifestDigest          string             `json:"manifestDigest,omitempty"`
	ManifestChanged         bool               `json:"manifestChanged"`
	CompatibilityError      string             `json:"compatibilityError,omitempty"`
	Status                  RunnerStatus       `json:"status"`
	Connected               bool               `json:"connected"`
	WorkspaceGitDiff        bool               `json:"workspaceGitDiff"`
	WorkspaceGitCommit      bool               `json:"workspaceGitCommit"`
	WorkspaceTerminal       bool               `json:"workspaceTerminal"`
	WorkspaceSessionCleanup bool               `json:"workspaceSessionCleanup"`
	WorkspaceBrowser        bool               `json:"workspaceBrowser"`
	Projects                bool               `json:"projects"`
	WorkspaceDiscovery      bool               `json:"workspaceDiscovery"`
	WorkspaceInspection     bool               `json:"workspaceInspection"`
	WorkspaceMessageHistory bool               `json:"workspaceMessageHistory"`
	WorkspaceCWD            bool               `json:"workspaceCwd"`
	WorkspaceInventory      bool               `json:"workspaceInventory"`
	RunCheckpoint           bool               `json:"runCheckpoint"`
	SessionExtensions       bool               `json:"sessionExtensions"`
	Reload                  bool               `json:"reload"`
	ActiveRunID             string             `json:"activeRunId,omitempty"`
	ActiveRunIDs            []string           `json:"activeRunIds,omitempty"`
	ConnectionID            string             `json:"connectionId,omitempty"`
	Generation              int64              `json:"generation"`
	ConnectedAt             time.Time          `json:"connectedAt,omitempty"`
	LastHeartbeatAt         time.Time          `json:"lastHeartbeatAt,omitempty"`
	CreatedAt               time.Time          `json:"createdAt"`
	UpdatedAt               time.Time          `json:"updatedAt"`
}

// Run is a snapshot of one top-level runner environment lease.
type Run struct {
	ID             string    `db:"id" json:"id"`
	ConversationID string    `db:"conversation_id" json:"conversationId"`
	RunnerID       string    `db:"runner_id" json:"runnerId"`
	Status         RunStatus `db:"status" json:"status"`
	ManifestDigest string    `db:"manifest_digest" json:"manifestDigest,omitempty"`
	ManifestJSON   string    `db:"manifest_json" json:"-"`
	Error          string    `db:"error" json:"error,omitempty"`
	CreatedAt      time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt      time.Time `db:"updated_at" json:"updatedAt"`
}

// RemovalResult describes durable state removed with one runner registration.
type RemovalResult struct {
	RunnerID                      string `json:"runnerId"`
	RemovedRuns                   int    `json:"removedRuns"`
	RemovedConversationAffinities int    `json:"removedConversationAffinities"`
}

type runnerEntry struct {
	Runner
	identity     string
	credentialID string
	link         Link
	ready        bool
}

func cloneRunnerEntry(entry *runnerEntry) *runnerEntry {
	if entry == nil {
		return nil
	}
	candidate := *entry
	candidate.ActiveRunIDs = append([]string(nil), entry.ActiveRunIDs...)
	return &candidate
}

func runnerActiveRunIDs(entry *runnerEntry) []string {
	if entry == nil {
		return nil
	}
	if len(entry.ActiveRunIDs) > 0 {
		return append([]string(nil), entry.ActiveRunIDs...)
	}
	if runID := strings.TrimSpace(entry.ActiveRunID); runID != "" {
		return []string{runID}
	}
	return nil
}

func setRunnerActiveRunIDs(entry *runnerEntry, runIDs []string) {
	if entry == nil {
		return
	}
	seen := make(map[string]struct{}, len(runIDs))
	normalized := make([]string, 0, len(runIDs))
	for _, raw := range runIDs {
		runID := strings.TrimSpace(raw)
		if runID == "" {
			continue
		}
		if _, exists := seen[runID]; exists {
			continue
		}
		seen[runID] = struct{}{}
		normalized = append(normalized, runID)
	}
	sort.Strings(normalized)
	entry.ActiveRunIDs = normalized
	entry.ActiveRunID = ""
	if len(normalized) == 1 {
		entry.ActiveRunID = normalized[0]
	}
}

func runnerHasActiveRun(entry *runnerEntry, runID string) bool {
	runID = strings.TrimSpace(runID)
	for _, activeRunID := range runnerActiveRunIDs(entry) {
		if activeRunID == runID {
			return true
		}
	}
	return false
}

func addRunnerActiveRun(entry *runnerEntry, runID string) {
	runIDs := runnerActiveRunIDs(entry)
	runIDs = append(runIDs, runID)
	setRunnerActiveRunIDs(entry, runIDs)
}

func removeRunnerActiveRun(entry *runnerEntry, runID string) {
	activeRunIDs := runnerActiveRunIDs(entry)
	filtered := activeRunIDs[:0]
	for _, activeRunID := range activeRunIDs {
		if activeRunID != strings.TrimSpace(runID) {
			filtered = append(filtered, activeRunID)
		}
	}
	setRunnerActiveRunIDs(entry, filtered)
}

type runEntry struct {
	Run
	environmentRevision int64
	environmentReload   bool
	environmentOps      int
	reloading           bool
	reservedToolNames   []string
	codeExecution       bool
	project             *protocol.ProjectGrant
	codeStopping        bool
	codeChildren        map[string]*codeChildRegistration
	sessionExtensions   *protocol.SessionExtensions
	checkpoint          *runCheckpoint
	connectionID        string
	generation          int64
	leaseCancel         context.CancelFunc
	missingHeartbeats   int
}

type runFence struct {
	runnerID     string
	runID        string
	connectionID string
	generation   int64
	link         Link
}

// Options configures registry liveness and test seams.
type Options struct {
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	RunLeaseGrace     time.Duration
	Now               func() time.Time
	NewID             func(prefix string) (string, error)
	Persistence       Persistence
	Credentials       CredentialAuthorizer
}

// Registry coordinates stable runner identity, live connection generations, and concurrent runs.
type Registry struct {
	mu                sync.RWMutex
	runners           map[string]*runnerEntry
	byIdentity        map[string]string
	runs              map[string]*runEntry
	affinities        *affinityIndex
	toolUpdates       *toolUpdateRouter
	toolForkers       map[toolForkKey]*toolForkRegistration
	modelHelpers      map[modelHelperKey]*modelHelperRegistration
	artifactTools     map[modelHelperKey]*artifactToolRegistration
	codeParents       map[modelHelperKey]*codeParentRegistration
	onRunFailure      func(string)
	heartbeatInterval time.Duration
	heartbeatTimeout  time.Duration
	runLeaseGrace     time.Duration
	now               func() time.Time
	newID             func(string) (string, error)
	persistence       Persistence
	credentials       CredentialAuthorizer
	ctx               context.Context
	cancel            context.CancelFunc
	closed            bool
}

type toolForkKey struct {
	runID      string
	toolCallID string
}

type toolForkRegistration struct {
	forker   llmtypes.ConversationForker
	toolName string
	ctx      context.Context // Nested forks inherit their child owner's lifetime.
}

// New creates a live registry and restores any configured durable state.
func New(parent context.Context, options Options) (*Registry, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	if options.HeartbeatInterval <= 0 {
		options.HeartbeatInterval = defaultHeartbeatInterval
	}
	if options.HeartbeatTimeout <= 0 {
		options.HeartbeatTimeout = defaultHeartbeatTimeout
	}
	if options.RunLeaseGrace <= 0 {
		options.RunLeaseGrace = defaultRunLeaseGrace
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.NewID == nil {
		options.NewID = randomID
	}
	r := &Registry{
		runners:           make(map[string]*runnerEntry),
		byIdentity:        make(map[string]string),
		runs:              make(map[string]*runEntry),
		affinities:        newAffinityIndex(),
		toolUpdates:       newToolUpdateRouter(),
		toolForkers:       make(map[toolForkKey]*toolForkRegistration),
		heartbeatInterval: options.HeartbeatInterval,
		heartbeatTimeout:  options.HeartbeatTimeout,
		runLeaseGrace:     options.RunLeaseGrace,
		now:               options.Now,
		newID:             options.NewID,
		persistence:       options.Persistence,
		credentials:       options.Credentials,
		ctx:               ctx,
		cancel:            cancel,
	}
	if r.persistence != nil {
		state, err := r.persistence.Load(ctx)
		if err != nil {
			cancel()
			_ = r.persistence.Close()
			return nil, errors.Wrap(err, "failed to restore runner registry")
		}
		if err := r.restore(state); err != nil {
			cancel()
			_ = r.persistence.Close()
			return nil, err
		}
	}
	go r.monitorLiveness()
	return r, nil
}

func (r *Registry) restore(state PersistedState) error {
	now := r.now().UTC()
	for _, runner := range state.Runners {
		if strings.TrimSpace(runner.ID) == "" || strings.TrimSpace(runner.Host.InstanceID) == "" || strings.TrimSpace(runner.Workspace.Path) == "" {
			return errors.New("persisted runner registration has incomplete identity")
		}
		identity := runnerIdentity(runner.Host.InstanceID, runner.Workspace.Path)
		if _, exists := r.runners[runner.ID]; exists {
			return errors.Errorf("duplicate persisted runner id %s", runner.ID)
		}
		if _, exists := r.byIdentity[identity]; exists {
			return errors.New("duplicate persisted runner workspace identity")
		}
		runner.Connected = false
		runner.ConnectionID = ""
		runner.ActiveRunID = ""
		runner.ActiveRunIDs = nil
		if runner.Status != RunnerStatusIncompatible {
			runner.Status = RunnerStatusOffline
		}
		if runner.CreatedAt.IsZero() {
			runner.CreatedAt = now
		}
		runner.UpdatedAt = now
		entry := &runnerEntry{Runner: runner, identity: identity}
		r.runners[runner.ID] = entry
		r.byIdentity[identity] = runner.ID
	}

	for _, run := range state.Runs {
		if strings.TrimSpace(run.ID) == "" || r.runners[run.RunnerID] == nil {
			return errors.New("persisted runner run has incomplete identity")
		}
		if run.Status == RunStatusOpening || run.Status == RunStatusRunning {
			run.Status = RunStatusLost
			run.Error = "server restarted while run was active"
			run.UpdatedAt = now
			if err := r.persistence.SaveRun(r.ctx, run); err != nil {
				return errors.Wrap(err, "failed to mark restored runner run lost")
			}
		}
		r.runs[run.ID] = &runEntry{Run: run}
	}

	for conversationID, affinity := range state.Affinities {
		if strings.TrimSpace(conversationID) == "" || r.runners[affinity.RunnerID] == nil {
			return errors.New("the conversation's saved runner assignment is invalid")
		}
		affinity.EnvironmentProfile = normalizeEnvironmentProfile(affinity.EnvironmentProfile)
		r.affinities.put(conversationID, affinity, true)
	}
	for _, entry := range r.runners {
		if err := r.persistence.SaveRunner(r.ctx, entry.Runner); err != nil {
			return errors.Wrap(err, "failed to mark restored runner offline")
		}
	}
	return nil
}

// Register upserts one stable workspace identity using the legacy shared-token trust model.
func (r *Registry) Register(params protocol.RegisterParams, link Link) (protocol.RegisterResult, error) {
	return r.register(params, link, RegistrationPrincipal{Mode: RegistrationAuthLegacy})
}

// RegisterAuthenticated upserts the runner identity authorized for one authenticated connection.
func (r *Registry) RegisterAuthenticated(params protocol.RegisterParams, link Link, principal RegistrationPrincipal) (protocol.RegisterResult, error) {
	return r.register(params, link, principal)
}

// EnsureOfflineRegistration creates or refreshes the durable runner identity being approved for device enrollment.
func (r *Registry) EnsureOfflineRegistration(request protocol.EnrollmentStartRequest) (Runner, error) {
	return r.EnsureEnrollmentRegistration(request, false)
}

// EnsureEnrollmentRegistration creates or refreshes the durable runner identity being approved for enrollment.
// A replacement approval may target a connected generation because the newly issued credential disconnects it.
func (r *Registry) EnsureEnrollmentRegistration(request protocol.EnrollmentStartRequest, replace bool) (Runner, error) {
	if r == nil {
		return Runner{}, errors.New("runner registry is required")
	}
	if err := request.Validate(); err != nil {
		return Runner{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return Runner{}, errors.New("runner registry is closed")
	}
	candidate, existing, err := r.enrollmentRegistrationCandidateLocked(request, replace)
	if err != nil {
		return Runner{}, err
	}
	if err := r.persistRunnerLocked(candidate); err != nil {
		return Runner{}, err
	}
	r.publishEnrollmentRegistrationLocked(candidate, existing)
	return candidate.Runner, nil
}

// CommitEnrollmentRegistration validates a proposed enrollment registration, invokes commit while
// registry state is fenced, and publishes it only after the durable approval succeeds.
func (r *Registry) CommitEnrollmentRegistration(request protocol.EnrollmentStartRequest, replace bool, commit func(Runner) error) (Runner, error) {
	if r == nil {
		return Runner{}, errors.New("runner registry is required")
	}
	if commit == nil {
		return Runner{}, errors.New("runner enrollment commit callback is required")
	}
	if err := request.Validate(); err != nil {
		return Runner{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return Runner{}, errors.New("runner registry is closed")
	}
	candidate, existing, err := r.enrollmentRegistrationCandidateLocked(request, replace)
	if err != nil {
		return Runner{}, err
	}
	if err := commit(candidate.Runner); err != nil {
		return Runner{}, err
	}
	r.publishEnrollmentRegistrationLocked(candidate, existing)
	return candidate.Runner, nil
}

func (r *Registry) enrollmentRegistrationCandidateLocked(request protocol.EnrollmentStartRequest, replace bool) (*runnerEntry, *runnerEntry, error) {
	identity := runnerIdentity(request.Host.InstanceID, request.Workspace.Path)
	now := r.now().UTC()
	if existingID := r.byIdentity[identity]; existingID != "" {
		entry := r.runners[existingID]
		if entry == nil {
			return nil, nil, errors.New("runner identity index is inconsistent")
		}
		candidate := cloneRunnerEntry(entry)
		if entry.Connected || entry.link != nil {
			if !replace {
				return nil, nil, errors.Wrapf(ErrRunnerConnected, "runner %s must be stopped before enrolling its credential", entry.ID)
			}
			return candidate, entry, nil
		}
		candidate.DisplayName = strings.TrimSpace(request.DisplayName)
		candidate.Host = request.Host
		candidate.Workspace = request.Workspace
		candidate.KodeletVersion = strings.TrimSpace(request.KodeletVersion)
		candidate.UpdatedAt = now
		if candidate.Status != RunnerStatusIncompatible {
			candidate.Status = RunnerStatusOffline
		}
		return candidate, entry, nil
	}
	runnerID, err := r.newID("runner")
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to generate runner id")
	}
	return &runnerEntry{
		Runner: Runner{
			ID:             runnerID,
			DisplayName:    strings.TrimSpace(request.DisplayName),
			Host:           request.Host,
			Workspace:      request.Workspace,
			KodeletVersion: strings.TrimSpace(request.KodeletVersion),
			Status:         RunnerStatusOffline,
			CreatedAt:      now,
			UpdatedAt:      now,
		},
		identity: identity,
	}, nil, nil
}

func (r *Registry) publishEnrollmentRegistrationLocked(candidate, existing *runnerEntry) {
	if existing != nil {
		existing.Runner = candidate.Runner
		return
	}
	r.byIdentity[candidate.identity] = candidate.ID
	r.runners[candidate.ID] = candidate
}

// register upserts one stable workspace identity and atomically replaces its live generation.
func (r *Registry) register(params protocol.RegisterParams, link Link, principal RegistrationPrincipal) (protocol.RegisterResult, error) {
	if r == nil {
		return protocol.RegisterResult{}, errors.New("runner registry is required")
	}
	if link == nil {
		return protocol.RegisterResult{}, errors.New("runner link is required")
	}
	if strings.TrimSpace(params.Host.InstanceID) == "" || strings.TrimSpace(params.Workspace.Path) == "" || strings.TrimSpace(params.Workspace.Name) == "" {
		return protocol.RegisterResult{}, params.Validate()
	}
	identity := runnerIdentity(params.Host.InstanceID, params.Workspace.Path)
	switch principal.Mode {
	case RegistrationAuthKey:
		if strings.TrimSpace(principal.CredentialID) == "" || strings.TrimSpace(principal.RunnerID) == "" {
			return protocol.RegisterResult{}, errors.New("key-authenticated runner principal is incomplete")
		}
		if strings.TrimSpace(principal.HostInstanceID) != strings.TrimSpace(params.Host.InstanceID) || strings.TrimSpace(principal.WorkspacePath) != strings.TrimSpace(params.Workspace.Path) {
			return protocol.RegisterResult{}, errors.New("runner registration identity does not match its enrolled credential")
		}
		if requestedID := strings.TrimSpace(params.RunnerID); requestedID != "" && requestedID != strings.TrimSpace(principal.RunnerID) {
			return protocol.RegisterResult{}, errors.New("runner id does not match its enrolled credential")
		}
		params.RunnerID = strings.TrimSpace(principal.RunnerID)
	case RegistrationAuthLegacy, "":
	default:
		return protocol.RegisterResult{}, errors.Errorf("unsupported runner authentication mode %q", principal.Mode)
	}

	connectionID, err := r.newID("conn")
	if err != nil {
		return protocol.RegisterResult{}, errors.Wrap(err, "failed to generate runner connection id")
	}
	now := r.now().UTC()

	var oldLink Link
	var lostConversationIDs []string
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return protocol.RegisterResult{}, errors.New("runner registry is closed")
	}
	if principal.Mode == RegistrationAuthKey {
		if r.credentials != nil {
			active, authorizeErr := r.credentials.RunnerCredentialActive(r.ctx, principal.CredentialID, principal.RunnerID, params.Host.InstanceID, params.Workspace.Path)
			if authorizeErr != nil {
				r.mu.Unlock()
				return protocol.RegisterResult{}, errors.Wrap(authorizeErr, "failed to validate runner credential")
			}
			if !active {
				r.mu.Unlock()
				return protocol.RegisterResult{}, errors.New("runner credential is invalid or revoked")
			}
		}
	}
	if !protocol.SupportsVersion(params.ProtocolVersions, protocol.Version) {
		err := r.recordIncompatibleLocked(params, identity, now)
		r.mu.Unlock()
		return protocol.RegisterResult{}, err
	}
	entry, isNew, err := r.registrationCandidateLocked(params, identity, now)
	if err != nil {
		r.mu.Unlock()
		return protocol.RegisterResult{}, err
	}
	oldLink = entry.link
	lostRuns := make([]*runEntry, 0, len(runnerActiveRunIDs(entry)))
	for _, runID := range runnerActiveRunIDs(entry) {
		currentRun := r.runs[runID]
		if currentRun == nil {
			r.mu.Unlock()
			return protocol.RegisterResult{}, errors.Errorf("runner active run %s is missing", runID)
		}
		candidate := *currentRun
		candidate.Status = RunStatusLost
		candidate.Error = "runner connection was replaced"
		candidate.UpdatedAt = now
		candidate.leaseCancel = nil
		lostRuns = append(lostRuns, &candidate)
	}
	entry.Generation++
	entry.ConnectionID = connectionID
	entry.credentialID = strings.TrimSpace(principal.CredentialID)
	entry.link = link
	entry.Host = params.Host
	entry.Workspace = params.Workspace
	entry.DisplayName = strings.TrimSpace(params.DisplayName)
	entry.KodeletVersion = strings.TrimSpace(params.KodeletVersion)
	entry.WorkspaceGitDiff = params.Capabilities.WorkspaceGitDiff
	entry.WorkspaceGitCommit = params.Capabilities.WorkspaceGitCommit
	entry.WorkspaceTerminal = params.Capabilities.WorkspaceTerminal
	entry.WorkspaceSessionCleanup = params.Capabilities.WorkspaceSessionCleanup
	entry.WorkspaceBrowser = params.Capabilities.WorkspaceBrowser
	entry.Projects = params.Capabilities.Projects
	entry.WorkspaceDiscovery = params.Capabilities.WorkspaceDiscovery
	entry.WorkspaceInspection = params.Capabilities.WorkspaceInspection
	entry.WorkspaceMessageHistory = params.Capabilities.WorkspaceMessageHistory
	entry.WorkspaceCWD = params.Capabilities.WorkspaceCWD
	entry.WorkspaceInventory = params.Capabilities.WorkspaceInventory
	entry.RunCheckpoint = params.Capabilities.RunCheckpoint
	entry.SessionExtensions = params.Capabilities.SessionExtensions
	entry.Reload = params.Capabilities.Reload
	entry.ManifestDigest = strings.TrimSpace(params.ManifestDigest)
	entry.ManifestChanged = false
	entry.CompatibilityError = ""
	entry.Connected = true
	entry.Status = RunnerStatusConnecting
	entry.ready = false
	setRunnerActiveRunIDs(entry, nil)
	entry.ConnectedAt = now
	entry.LastHeartbeatAt = now
	entry.UpdatedAt = now
	if r.persistence != nil {
		if len(lostRuns) > 0 {
			runs := make([]Run, 0, len(lostRuns))
			for _, lostRun := range lostRuns {
				runs = append(runs, lostRun.Run)
			}
			err = r.persistence.SaveRunnerAndRuns(r.ctx, entry.Runner, runs)
		} else {
			err = r.persistence.SaveRunner(r.ctx, entry.Runner)
		}
		if err != nil {
			r.mu.Unlock()
			return protocol.RegisterResult{}, err
		}
	}
	if isNew {
		r.byIdentity[identity] = entry.ID
	}
	r.runners[entry.ID] = entry
	for _, lostRun := range lostRuns {
		currentRun := r.runs[lostRun.ID]
		if currentRun != nil && currentRun.leaseCancel != nil {
			currentRun.leaseCancel()
		}
		if lostRun.leaseCancel != nil {
			lostRun.leaseCancel()
			lostRun.leaseCancel = nil
		}
		r.runs[lostRun.ID] = lostRun
		r.affinities.deactivate(lostRun.ConversationID)
		r.clearRunTransientStateLocked(lostRun.ID)
		lostConversationIDs = append(lostConversationIDs, lostRun.ConversationID)
	}
	result := protocol.RegisterResult{
		RunnerID:              entry.ID,
		ProtocolVersion:       protocol.Version,
		ConnectionID:          entry.ConnectionID,
		Generation:            entry.Generation,
		HeartbeatIntervalMS:   r.heartbeatInterval.Milliseconds(),
		RemoteProfiles:        true,
		ConversationHierarchy: true,
		CodeExecution:         true,
	}
	r.mu.Unlock()

	for _, conversationID := range lostConversationIDs {
		r.notifyRunFailure(conversationID)
	}
	if oldLink != nil && oldLink != link {
		_ = oldLink.Close()
	}
	go r.watchConnection(result, link)
	return result, nil
}

func (r *Registry) watchConnection(registration protocol.RegisterResult, link Link) {
	select {
	case <-linkTransportDone(link):
		cause := link.Err()
		if cause == nil {
			cause = errors.New("runner connection closed")
		}
		r.Detach(registration.RunnerID, registration.ConnectionID, registration.Generation, cause)
	case <-r.ctx.Done():
	}
}

func linkTransportDone(link Link) <-chan struct{} {
	if transport, ok := link.(interface{ TransportDone() <-chan struct{} }); ok {
		return transport.TransportDone()
	}
	return link.Done()
}

func (r *Registry) registrationCandidateLocked(params protocol.RegisterParams, identity string, now time.Time) (*runnerEntry, bool, error) {
	existingID := r.byIdentity[identity]
	if requestedID := strings.TrimSpace(params.RunnerID); requestedID != "" {
		if entry := r.runners[requestedID]; entry != nil && entry.identity != identity {
			return nil, false, errors.New("runner id belongs to another host workspace")
		}
		if existingID != "" && existingID != requestedID {
			return nil, false, errors.New("host workspace is registered under another runner id")
		}
		if existingID == "" && r.runners[requestedID] == nil {
			return nil, false, errors.Wrap(ErrRunnerNotFound, "runner id is not known to this server")
		}
	}

	entry := r.runners[existingID]
	if entry != nil {
		return cloneRunnerEntry(entry), false, nil
	}
	runnerID, err := r.newID("runner")
	if err != nil {
		return nil, false, errors.Wrap(err, "failed to generate runner id")
	}
	return &runnerEntry{
		Runner: Runner{
			ID:        runnerID,
			CreatedAt: now,
			UpdatedAt: now,
		},
		identity: identity,
	}, true, nil
}

func (r *Registry) recordIncompatibleLocked(params protocol.RegisterParams, identity string, now time.Time) error {
	message := errors.Errorf("runner does not support protocol version %d", protocol.Version)
	entry, isNew, err := r.registrationCandidateLocked(params, identity, now)
	if err != nil {
		return err
	}
	entry.Host = params.Host
	entry.Workspace = params.Workspace
	entry.DisplayName = strings.TrimSpace(params.DisplayName)
	entry.KodeletVersion = strings.TrimSpace(params.KodeletVersion)
	entry.WorkspaceGitDiff = params.Capabilities.WorkspaceGitDiff
	entry.WorkspaceGitCommit = params.Capabilities.WorkspaceGitCommit
	entry.WorkspaceTerminal = params.Capabilities.WorkspaceTerminal
	entry.WorkspaceSessionCleanup = params.Capabilities.WorkspaceSessionCleanup
	entry.WorkspaceBrowser = params.Capabilities.WorkspaceBrowser
	entry.Projects = params.Capabilities.Projects
	entry.WorkspaceDiscovery = params.Capabilities.WorkspaceDiscovery
	entry.WorkspaceInspection = params.Capabilities.WorkspaceInspection
	entry.WorkspaceMessageHistory = params.Capabilities.WorkspaceMessageHistory
	entry.WorkspaceCWD = params.Capabilities.WorkspaceCWD
	entry.WorkspaceInventory = params.Capabilities.WorkspaceInventory
	entry.RunCheckpoint = params.Capabilities.RunCheckpoint
	entry.SessionExtensions = params.Capabilities.SessionExtensions
	entry.Reload = params.Capabilities.Reload
	entry.ManifestDigest = strings.TrimSpace(params.ManifestDigest)
	entry.CompatibilityError = message.Error()
	entry.UpdatedAt = now
	if !entry.Connected {
		entry.Status = RunnerStatusIncompatible
	}
	if err := r.persistRunnerLocked(entry); err != nil {
		return err
	}
	if isNew {
		r.byIdentity[identity] = entry.ID
	}
	r.runners[entry.ID] = entry
	return message
}

// DisconnectRunnerExceptCredential closes a live runner unless it already uses the newly approved credential.
func (r *Registry) DisconnectRunnerExceptCredential(runnerID, allowedCredentialID string, cause error) {
	if r == nil {
		return
	}
	runnerID = strings.TrimSpace(runnerID)
	allowedCredentialID = strings.TrimSpace(allowedCredentialID)
	now := r.now().UTC()
	r.mu.Lock()
	entry := r.runners[runnerID]
	if entry == nil || entry.link == nil || entry.credentialID == allowedCredentialID {
		r.mu.Unlock()
		return
	}
	link := entry.link
	entry.link = nil
	entry.credentialID = ""
	entry.Connected = false
	entry.Status = RunnerStatusOffline
	entry.ready = false
	entry.ConnectionID = ""
	entry.UpdatedAt = now
	lostRuns := make([]*runEntry, 0, len(runnerActiveRunIDs(entry)))
	conversationIDs := make([]string, 0, len(runnerActiveRunIDs(entry)))
	for _, runID := range runnerActiveRunIDs(entry) {
		lostRun := r.runs[runID]
		if lostRun == nil {
			continue
		}
		conversationIDs = append(conversationIDs, lostRun.ConversationID)
		r.finishRunLocked(runID, RunStatusLost, errorString(cause), now)
		lostRuns = append(lostRuns, lostRun)
	}
	if len(lostRuns) > 0 {
		r.logPersistenceError("failed to persist credential-replaced runner and lost runs", r.persistRunnerAndRunsLocked(entry, lostRuns))
	} else {
		r.logPersistenceError("failed to persist credential-replaced runner", r.persistRunnerLocked(entry))
	}
	r.mu.Unlock()
	for _, conversationID := range conversationIDs {
		r.notifyRunFailure(conversationID)
	}
	_ = link.Close()
}

// Detach marks a connection offline only when it is still the current fenced generation.
func (r *Registry) Detach(runnerID, connectionID string, generation int64, cause error) {
	if r == nil {
		return
	}
	now := r.now().UTC()
	r.mu.Lock()
	entry := r.runners[strings.TrimSpace(runnerID)]
	if entry == nil || entry.ConnectionID != connectionID || entry.Generation != generation {
		r.mu.Unlock()
		return
	}
	entry.link = nil
	entry.credentialID = ""
	entry.Connected = false
	entry.Status = RunnerStatusOffline
	entry.ready = false
	entry.ConnectionID = ""
	entry.UpdatedAt = now
	lostRuns := make([]*runEntry, 0, len(runnerActiveRunIDs(entry)))
	conversationIDs := make([]string, 0, len(runnerActiveRunIDs(entry)))
	for _, runID := range runnerActiveRunIDs(entry) {
		lostRun := r.runs[runID]
		if lostRun == nil {
			continue
		}
		conversationIDs = append(conversationIDs, lostRun.ConversationID)
		r.finishRunLocked(runID, RunStatusLost, errorString(cause), now)
		lostRuns = append(lostRuns, lostRun)
	}
	if len(lostRuns) > 0 {
		r.logPersistenceError("failed to persist detached runner and lost runs", r.persistRunnerAndRunsLocked(entry, lostRuns))
	} else {
		r.logPersistenceError("failed to persist detached runner", r.persistRunnerLocked(entry))
	}
	r.mu.Unlock()
	for _, conversationID := range conversationIDs {
		r.notifyRunFailure(conversationID)
	}
}

// Heartbeat applies application health from the current connection generation.
func (r *Registry) Heartbeat(runnerID, connectionID string, generation int64, params protocol.HeartbeatParams) error {
	if strings.TrimSpace(params.RunnerID) == "" {
		return errors.New("runnerId is required")
	}
	if params.Generation <= 0 {
		return errors.New("generation must be positive")
	}
	if strings.TrimSpace(params.RunnerID) != strings.TrimSpace(runnerID) || params.Generation != generation {
		return errors.New("heartbeat identity does not match registered connection")
	}
	activeRunIDs, runSetErr := params.NormalizedActiveRunIDs()
	var stateErr error
	switch params.State {
	case protocol.RunnerStateIdle, protocol.RunnerStateRunning, protocol.RunnerStateStopping, protocol.RunnerStateError:
	default:
		stateErr = errors.Errorf("unsupported runner state %q", params.State)
	}
	if runSetErr == nil && stateErr == nil {
		switch params.State {
		case protocol.RunnerStateIdle:
			if len(activeRunIDs) > 0 {
				stateErr = errors.New("idle heartbeat cannot report active runs")
			}
		case protocol.RunnerStateRunning, protocol.RunnerStateStopping:
			if len(activeRunIDs) == 0 {
				stateErr = errors.New("active heartbeat state requires active runs")
			}
		}
	}

	r.mu.Lock()
	entry, err := r.currentRunnerLocked(runnerID, connectionID, generation)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	now := r.now().UTC()
	entry.LastHeartbeatAt = now
	entry.ManifestDigest = strings.TrimSpace(params.ManifestDigest)
	entry.UpdatedAt = now
	mismatchExpectedRunIDs := runnerActiveRunIDs(entry)
	runsMatch := runSetErr != nil || r.heartbeatRunIDsMatchLocked(mismatchExpectedRunIDs, activeRunIDs)
	expectedRunIDs := mismatchExpectedRunIDs
	var reconciledRuns []*runEntry
	var lostConversationIDs []string
	if runSetErr == nil && stateErr == nil {
		reconciledRuns, lostConversationIDs = r.reconcileMissingRunsLocked(entry, activeRunIDs, now)
		expectedRunIDs = runnerActiveRunIDs(entry)
	}
	if runSetErr == nil && stateErr == nil {
		entry.ready = true
		if params.State == protocol.RunnerStateError {
			entry.Status = RunnerStatusError
		} else if len(expectedRunIDs) > 0 {
			entry.Status = RunnerStatusBusy
		} else {
			entry.Status = RunnerStatusIdle
		}
	}
	var persistenceErr error
	if len(reconciledRuns) > 0 {
		persistenceErr = r.persistRunnerAndRunsLocked(entry, reconciledRuns)
	}
	r.mu.Unlock()
	r.logPersistenceError("failed to persist heartbeat run reconciliation", persistenceErr)
	for _, conversationID := range lostConversationIDs {
		r.notifyRunFailure(conversationID)
	}

	if runSetErr == nil && !runsMatch {
		logger.G(r.ctx).
			WithField("runner_id", strings.TrimSpace(runnerID)).
			WithField("generation", generation).
			WithField("expected_run_ids", mismatchExpectedRunIDs).
			WithField("reported_run_ids", activeRunIDs).
			Warn("runner reported a different set of active runs than the server; see expected_run_ids and reported_run_ids")
	}
	if runSetErr != nil {
		return runSetErr
	}
	return stateErr
}

func (r *Registry) reconcileMissingRunsLocked(entry *runnerEntry, reportedRunIDs []string, now time.Time) ([]*runEntry, []string) {
	reported := make(map[string]struct{}, len(reportedRunIDs))
	for _, runID := range reportedRunIDs {
		reported[runID] = struct{}{}
	}
	reconciled := make([]*runEntry, 0)
	conversationIDs := make([]string, 0)
	for _, runID := range runnerActiveRunIDs(entry) {
		run := r.runs[runID]
		if run == nil {
			continue
		}
		if _, exists := reported[runID]; exists || run.Status == RunStatusOpening {
			run.missingHeartbeats = 0
			continue
		}
		run.missingHeartbeats++
		if run.missingHeartbeats < missingRunHeartbeatLimit {
			continue
		}
		message := fmt.Sprintf("runner stopped reporting active run for %d consecutive heartbeats", run.missingHeartbeats)
		conversationIDs = append(conversationIDs, run.ConversationID)
		r.finishRunLocked(runID, RunStatusLost, message, now)
		reconciled = append(reconciled, run)
	}
	return reconciled, conversationIDs
}

func (r *Registry) heartbeatRunIDsMatchLocked(expected, reported []string) bool {
	expectedSet := make(map[string]struct{}, len(expected))
	for _, runID := range expected {
		expectedSet[runID] = struct{}{}
	}
	reportedSet := make(map[string]struct{}, len(reported))
	for _, runID := range reported {
		if _, exists := expectedSet[runID]; !exists {
			return false
		}
		reportedSet[runID] = struct{}{}
	}
	for _, runID := range expected {
		if _, exists := reportedSet[runID]; exists {
			continue
		}
		run := r.runs[runID]
		if run == nil || run.Status != RunStatusOpening {
			return false
		}
	}
	return true
}

// ManifestChanged updates the idle manifest digest for the current generation.
func (r *Registry) ManifestChanged(runnerID, connectionID string, generation int64, params protocol.ManifestChangedParams) error {
	if params.RunnerID != runnerID || params.Generation != generation {
		return errors.New("manifest notification identity does not match registered connection")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, err := r.currentRunnerLocked(runnerID, connectionID, generation)
	if err != nil {
		return err
	}
	digest := strings.TrimSpace(params.ManifestDigest)
	if digest != entry.ManifestDigest {
		entry.ManifestChanged = true
	}
	entry.ManifestDigest = digest
	entry.UpdatedAt = r.now().UTC()
	return r.persistRunnerLocked(entry)
}

// OpenRun reserves a run lease, opens the remote environment, validates its manifest, and marks the run active.
func (r *Registry) OpenRun(ctx context.Context, runnerID string, params protocol.RunOpenParams) (runnerpayload.Manifest, error) {
	if err := params.Validate(); err != nil {
		return runnerpayload.Manifest{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runnerID = strings.TrimSpace(runnerID)
	now := r.now().UTC()

	r.mu.Lock()
	entry := r.runners[runnerID]
	if entry == nil {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("runner not found")
	}
	checkpoint, _ := ctx.Value(runCheckpointKey{}).(*runCheckpoint)
	if params.RequireCheckpoint && (checkpoint == nil || !entry.RunCheckpoint) {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("this runner cannot save conversations before starting work; update the runner")
	}
	if params.SessionExtensions != nil && !entry.SessionExtensions {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("this runner does not support session extensions; update the runner")
	}
	if params.Reload && !entry.Reload {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("this runner does not support reload; update the runner")
	}
	environmentProfile := normalizeEnvironmentProfile(params.Agent.EnvironmentProfile)
	reservedAffinity := false
	if affinity, exists := r.affinities.get(params.ConversationID); exists && affinity.RunnerID != runnerID {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.Errorf("conversation is bound to runner %s", affinity.RunnerID)
	}
	if affinity, exists := r.affinities.get(params.ConversationID); exists && affinity.EnvironmentProfile != environmentProfile {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, environmentProfileLockedError(affinity.EnvironmentProfile, environmentProfile)
	}
	if !entry.Connected || entry.link == nil {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("runner is offline")
	}
	if !entry.ready {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("runner has not completed its initial heartbeat")
	}
	if entry.Status != RunnerStatusIdle && entry.Status != RunnerStatusBusy {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.Errorf("runner is not available: %s", entry.Status)
	}
	if activeRunID := r.affinities.activeRun(params.ConversationID); activeRunID != "" {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.Errorf("conversation already has active run %s", activeRunID)
	}
	if _, exists := r.runs[params.RunID]; exists {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("run id already exists")
	}
	if _, exists := r.affinities.get(params.ConversationID); !exists {
		if err := r.reserveConversationAffinityLocked(params.ConversationID, runnerID, environmentProfile); err != nil {
			r.mu.Unlock()
			return runnerpayload.Manifest{}, err
		}
		reservedAffinity = true
	}

	link := entry.link
	connectionID := entry.ConnectionID
	generation := entry.Generation
	fence := runFence{
		runnerID:     runnerID,
		runID:        params.RunID,
		connectionID: connectionID,
		generation:   generation,
		link:         link,
	}
	leaseCtx, leaseCancel := context.WithCancel(context.Background())
	runnerCandidate := cloneRunnerEntry(entry)
	addRunnerActiveRun(runnerCandidate, params.RunID)
	runnerCandidate.Status = RunnerStatusBusy
	runnerCandidate.UpdatedAt = now
	run := &runEntry{
		Run: Run{
			ID:             params.RunID,
			ConversationID: params.ConversationID,
			RunnerID:       runnerID,
			Status:         RunStatusOpening,
			CreatedAt:      now,
			UpdatedAt:      now,
		},
		connectionID:      connectionID,
		generation:        generation,
		leaseCancel:       leaseCancel,
		codeExecution:     params.CodeExecution,
		project:           params.Project,
		checkpoint:        checkpoint,
		reservedToolNames: slices.Clone(params.ReservedToolNames),
	}
	if params.SessionExtensions != nil {
		run.sessionExtensions = &protocol.SessionExtensions{
			ID: params.SessionExtensions.ID, ExtensionIDs: append([]string(nil), params.SessionExtensions.ExtensionIDs...),
		}
	}
	if checkpoint != nil {
		stop := context.AfterFunc(leaseCtx, checkpoint.cancel)
		defer stop()
	}
	if err := r.persistRunnerAndRunLocked(runnerCandidate, run); err != nil {
		leaseCancel()
		if reservedAffinity {
			r.affinities.releasePending(params.ConversationID)
		}
		r.mu.Unlock()
		return runnerpayload.Manifest{}, err
	}
	r.runners[runnerID] = runnerCandidate
	r.affinities.activate(params.ConversationID, params.RunID)
	r.runs[params.RunID] = run
	r.mu.Unlock()
	go r.watchRunLease(ctx, leaseCtx.Done(), fence)

	var manifest runnerpayload.Manifest
	if err := link.Call(ctx, protocol.MethodRunOpen, params, &manifest); err != nil {
		var rpcErr *protocol.RPCError
		return runnerpayload.Manifest{}, r.reconcileOpeningFailure(fence, err, errors.As(err, &rpcErr))
	}
	if checkpoint != nil {
		r.mu.RLock()
		complete := checkpoint.complete && checkpoint.cwd == manifest.WorkingDirectory
		r.mu.RUnlock()
		if !complete {
			return runnerpayload.Manifest{}, r.reconcileOpeningFailure(fence, errors.New("the runner did not confirm that the conversation was saved before starting work"), false)
		}
	}
	if err := validateManifest(manifest, runnerID, params, generation); err != nil {
		return runnerpayload.Manifest{}, r.reconcileOpeningFailure(fence, err, false)
	}
	if manifest.Capabilities.EnvironmentReload && manifest.EnvironmentRevision != 1 {
		return runnerpayload.Manifest{}, r.reconcileOpeningFailure(fence, errors.New("runner must begin at environment revision 1"), false)
	}
	manifestPayload, err := json.Marshal(manifest)
	if err != nil {
		wrapped := errors.Wrap(err, "failed to encode runner manifest snapshot")
		return runnerpayload.Manifest{}, r.reconcileOpeningFailure(fence, wrapped, false)
	}

	r.mu.Lock()
	current, err := r.currentRunnerLocked(runnerID, connectionID, generation)
	if err != nil || current.link != link || !runnerHasActiveRun(current, params.RunID) {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("runner connection changed while opening run")
	}
	run = r.runs[params.RunID]
	if run == nil {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("run is no longer opening")
	}
	if run.Status != RunStatusOpening {
		status := run.Status
		message := run.Error
		r.mu.Unlock()
		return runnerpayload.Manifest{}, r.closeRunInterruptedDuringOpen(params.RunID, status, message)
	}
	runCandidate := *run
	runCandidate.Status = RunStatusRunning
	runCandidate.ManifestDigest = manifest.Digest
	runCandidate.ManifestJSON = string(manifestPayload)
	runCandidate.environmentRevision = manifest.EnvironmentRevision
	runCandidate.environmentReload = manifest.Capabilities.EnvironmentReload
	now = r.now().UTC()
	runCandidate.UpdatedAt = now
	runnerCandidate = cloneRunnerEntry(current)
	if manifest.WorkingDirectory == current.Workspace.Path {
		runnerCandidate.ManifestDigest = manifest.Digest
		runnerCandidate.ManifestChanged = false
	}
	runnerCandidate.UpdatedAt = now
	if err := r.persistRunnerAndRunLocked(runnerCandidate, &runCandidate); err != nil {
		r.mu.Unlock()
		return runnerpayload.Manifest{}, r.reconcileOpeningFailure(fence, err, false)
	}
	r.runners[runnerID] = runnerCandidate
	r.runs[params.RunID] = &runCandidate
	r.mu.Unlock()
	return manifest, nil
}

// ReloadRun replaces one conversation's environment without releasing its run lease.
// A refusal leaves the old snapshot intact; an uncertain handoff stops the run.
func (r *Registry) ReloadRun(ctx context.Context, params protocol.RunReloadParams) (runnerpayload.RunReloadResult, error) {
	params.RunID = strings.TrimSpace(params.RunID)
	if err := ctx.Err(); err != nil {
		return runnerpayload.RunReloadResult{}, err
	}
	r.mu.Lock()
	link, err := r.activeRunLinkLocked(params.RunID, false)
	if err != nil {
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{}, err
	}
	run := r.runs[params.RunID]
	if run.Status != RunStatusRunning || !run.environmentReload {
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{}, errors.New("run does not support environment reload")
	}
	if params.ExpectedEnvironmentRevision != run.environmentRevision {
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{}, errors.New("environment revision is stale")
	}
	if run.environmentOps != 0 {
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{Refusal: "cannot reload while environment operations are active"}, nil
	}
	var previous runnerpayload.Manifest
	if err := json.Unmarshal([]byte(run.ManifestJSON), &previous); err != nil {
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{}, errors.Wrap(err, "invalid pinned environment manifest")
	}
	fence := runFence{run.RunnerID, run.ID, run.connectionID, run.generation, link}
	validation := protocol.RunOpenParams{
		RunID: run.ID, ExpectedCWD: previous.WorkingDirectory,
		EnvironmentReload: true, SessionExtensions: run.sessionExtensions,
		ReservedToolNames: run.reservedToolNames,
	}
	run.reloading = true
	r.mu.Unlock()

	var result runnerpayload.RunReloadResult
	if err := link.Call(ctx, protocol.MethodRunReload, params, &result); err != nil {
		return runnerpayload.RunReloadResult{}, r.failReload(fence, err)
	}
	if err := ctx.Err(); err != nil {
		return runnerpayload.RunReloadResult{}, r.failReload(fence, err)
	}
	var snapshot []byte
	if result.Refusal == "" {
		err = validateManifest(result.Manifest, fence.runnerID, validation, fence.generation)
		if err == nil && (!result.Manifest.Capabilities.EnvironmentReload || result.Manifest.EnvironmentRevision != params.ExpectedEnvironmentRevision+1) {
			err = errors.New("reloaded manifest must advance the environment revision by one")
		}
		if err == nil {
			snapshot, err = json.Marshal(result.Manifest)
		}
		if err != nil {
			return runnerpayload.RunReloadResult{}, r.failReload(fence, err)
		}
	}
	r.mu.Lock()
	run = r.runs[params.RunID]
	runner := r.runners[fence.runnerID]
	if !runMatchesFence(run, fence) || !runnerMatchesFence(runner, fence) ||
		!runnerHasActiveRun(runner, params.RunID) || run.Status != RunStatusRunning || run.codeStopping || ctx.Err() != nil {
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{}, r.failReload(fence, errors.New("run stopped or connection changed during environment reload"))
	}
	if result.Refusal != "" {
		run.reloading = false
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{Refusal: result.Refusal}, nil
	}
	candidate := *run
	candidate.ManifestDigest = result.Manifest.Digest
	candidate.ManifestJSON = string(snapshot)
	candidate.environmentRevision = result.Manifest.EnvironmentRevision
	candidate.UpdatedAt = r.now().UTC()
	candidate.reloading = false
	if err := r.persistRunnerAndRunLocked(runner, &candidate); err != nil {
		r.mu.Unlock()
		return runnerpayload.RunReloadResult{}, r.failReload(fence, err)
	}
	r.runs[params.RunID] = &candidate
	r.mu.Unlock()
	return result, nil
}

func (r *Registry) failReload(fence runFence, cause error) error {
	r.mu.Lock()
	run := r.runs[fence.runID]
	status := RunStatusFailed
	if runMatchesFence(run, fence) {
		switch run.Status {
		case RunStatusCanceled:
			status = RunStatusCanceled
		case RunStatusRunning:
			run.Status = RunStatusFailed
		}
		run.codeStopping = true
	}
	r.mu.Unlock()
	// A replacement may already have committed and retained new workers even
	// when its reply or persistence failed. Normal close preserves those leases;
	// cancel them first on the original connection, never a replacement link.
	cleanupCtx, cancel := context.WithTimeout(context.Background(), openingCleanupTimeout)
	cancelErr := fence.link.Call(cleanupCtx, protocol.MethodRunCancel, protocol.RunCancelParams{
		RunID: fence.runID, Reason: "environment reload failed",
	}, nil)
	cancel()
	if cancelErr != nil {
		status = RunStatusLost
		cause = errors.Wrapf(cause, "environment reload outcome is uncertain; background worker cancellation was not confirmed: %v", cancelErr)
	}
	// Give close its own bounded context so cancellation timing out cannot skip
	// the attempt to release the run's remaining resources.
	confirmed, cleanupErr := closeRemoteOpeningRun(fence.link, fence.runID)
	if !confirmed {
		status = RunStatusLost
		cause = errors.Wrapf(cause, "environment reload outcome is uncertain; cleanup failed: %v", cleanupErr)
	}
	r.finishRunForFence(fence, status, cause.Error())
	return cause
}

// beginEnvironmentOperation atomically admits work against one snapshot. Reload
// never overlaps admitted work, including the cleanup of code-mode children.
func (r *Registry) beginEnvironmentOperation(runID string, revision int64) (Link, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	link, err := r.activeRunLinkLocked(runID, false)
	if err != nil {
		return nil, nil, err
	}
	run := r.runs[strings.TrimSpace(runID)]
	if run.environmentRevision != revision {
		return nil, nil, errors.New("environment revision is stale")
	}
	run.environmentOps++
	return link, func() {
		r.mu.Lock()
		// Opening completion and connection reconciliation may publish a copied
		// entry while a UI operation is admitted. Release the current fenced entry.
		if current := r.runs[run.ID]; current != nil && current.connectionID == run.connectionID && current.generation == run.generation {
			current.environmentOps--
		}
		r.mu.Unlock()
	}, nil
}

// CallRun invokes an environment-scoped runner method after generation,
// active-run and environment revision validation.
func (r *Registry) CallRun(ctx context.Context, runID, method string, params any, result any) error {
	if method == protocol.MethodRunReload {
		return errors.New("use ReloadRun to replace an environment")
	}
	revision, err := r.callEnvironmentRevision(runID, params)
	if err != nil {
		return err
	}
	link, finish, err := r.beginEnvironmentOperation(runID, revision)
	if err != nil {
		return err
	}
	defer finish()
	return link.Call(ctx, method, params, result)
}

// callEnvironmentRevision returns the snapshot a run call was prepared for.
// Unknown payloads, including pointers, fail loudly instead of defaulting to
// revision 0, which is stale for every reload-capable run.
func (r *Registry) callEnvironmentRevision(runID string, params any) (int64, error) {
	switch value := params.(type) {
	case runnerpayload.CommandExecuteParams:
		return value.EnvironmentRevision, nil
	case runnerpayload.LifecycleDispatchParams:
		return value.EnvironmentRevision, nil
	case runnerpayload.ShortcutExecuteParams:
		return value.EnvironmentRevision, nil
	case runnerpayload.UISurfaceInputParams, runnerpayload.UISurfaceResizeParams, runnerpayload.UISurfaceInvalidateParams:
		// Persistent UI messages carry their own surface lifecycle identity.
		// Gate them against reload without changing the existing UI wire format.
		r.mu.RLock()
		defer r.mu.RUnlock()
		if run := r.runs[strings.TrimSpace(runID)]; run != nil {
			return run.environmentRevision, nil
		}
		return 0, nil
	default:
		return 0, errors.Errorf("run calls need an environment-scoped payload with a known revision, got %T", params)
	}
}

// ValidateRunnerCall checks that one connected runner generation can serve a workspace-scoped method.
func (r *Registry) ValidateRunnerCall(runnerID string, generation int64, method string) error {
	if r == nil {
		return errors.New("runner registry is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _, _, err := r.runnerCallTargetLocked(runnerID, generation, method)
	return err
}

// CallRunner invokes a workspace-scoped method on one expected generation of a connected runner.
func (r *Registry) CallRunner(ctx context.Context, runnerID string, generation int64, method string, params any, result any) error {
	if r == nil {
		return errors.New("runner registry is required")
	}
	r.mu.Lock()
	link, connectionID, selectedGeneration, err := r.runnerCallTargetLocked(runnerID, generation, method)
	r.mu.Unlock()
	if err != nil {
		return err
	}

	if err := link.Call(ctx, method, params, result); err != nil {
		return err
	}

	r.mu.Lock()
	current := r.runners[strings.TrimSpace(runnerID)]
	valid := current != nil && current.Connected && current.link == link && current.ConnectionID == connectionID && current.Generation == selectedGeneration
	r.mu.Unlock()
	if !valid {
		return errors.New("runner connection changed during workspace operation")
	}
	return nil
}

func (r *Registry) runnerCallTargetLocked(runnerID string, generation int64, method string) (Link, string, int64, error) {
	runnerID = strings.TrimSpace(runnerID)
	if runnerID == "" {
		return nil, "", 0, errors.New("runner id is required")
	}
	entry := r.runners[runnerID]
	if entry == nil {
		return nil, "", 0, ErrRunnerNotFound
	}
	if !entry.Connected || entry.link == nil {
		return nil, "", 0, errors.New("runner is offline")
	}
	if !entry.ready {
		return nil, "", 0, errors.New("runner has not completed its initial heartbeat")
	}
	if entry.Status == RunnerStatusIncompatible || entry.Status == RunnerStatusError {
		return nil, "", 0, errors.Errorf("runner is not available: %s", entry.Status)
	}
	if generation <= 0 {
		return nil, "", 0, errors.New("runner generation is required")
	}
	if entry.Generation != generation {
		return nil, "", 0, errors.New("runner connection changed before workspace operation")
	}
	if !runnerSupportsWorkspaceMethod(entry, method) {
		return nil, "", 0, errors.Wrapf(ErrRunnerCapabilityUnsupported, "%s", method)
	}
	return entry.link, entry.ConnectionID, entry.Generation, nil
}

func runnerSupportsWorkspaceMethod(entry *runnerEntry, method string) bool {
	if entry == nil {
		return false
	}
	switch method {
	case protocol.MethodWorkspaceInspect:
		return entry.WorkspaceInspection
	case protocol.MethodWorkspaceMessageHistory:
		return entry.WorkspaceMessageHistory
	case protocol.MethodWorkspaceDiscover, protocol.MethodWorkspaceCWDHints:
		return entry.WorkspaceDiscovery
	case protocol.MethodWorkspaceInventory:
		return entry.WorkspaceInventory
	case protocol.MethodWorkspacePanelTemplates:
		return entry.Projects
	case protocol.MethodWorkspaceGitDiff:
		return entry.WorkspaceGitDiff
	case protocol.MethodWorkspaceGitPrepare, protocol.MethodWorkspaceGitCommit:
		return entry.WorkspaceGitCommit
	case protocol.MethodWorkspaceSessionsDiscard, protocol.MethodWorkspaceSessionsHeartbeat:
		return entry.WorkspaceSessionCleanup
	case protocol.MethodWorkspaceBrowserOpen, protocol.MethodWorkspaceBrowserConnect,
		protocol.MethodWorkspaceBrowserStop, protocol.MethodWorkspaceBrowserAsset:
		return entry.WorkspaceBrowser
	case protocol.MethodWorkspaceTerminalOpen,
		protocol.MethodWorkspaceTerminalClose,
		protocol.MethodWorkspaceTerminalRead,
		protocol.MethodWorkspaceTerminalInput,
		protocol.MethodWorkspaceTerminalResize:
		return entry.WorkspaceTerminal
	default:
		return false
	}
}

// ExecuteTool invokes tool.execute and routes replaceable transient updates to the supplied sink.
func (r *Registry) ExecuteTool(ctx context.Context, params runnerpayload.ToolExecuteParams, updates func(runnerpayload.ToolUpdateParams)) (runnerpayload.ToolExecuteResult, error) {
	link, finish, err := r.beginEnvironmentOperation(params.RunID, params.EnvironmentRevision)
	if err != nil {
		return runnerpayload.ToolExecuteResult{}, err
	}
	defer finish()
	cleanupArtifacts, err := r.registerArtifactTool(ctx, params)
	if err != nil {
		return runnerpayload.ToolExecuteResult{}, err
	}
	defer cleanupArtifacts()
	if params.Name == "code_execute" {
		cleanupCode, err := r.registerCodeParent(ctx, params)
		if err != nil {
			return runnerpayload.ToolExecuteResult{}, err
		}
		defer cleanupCode()
	}
	params.WantUpdates = updates != nil
	cleanup := func() {}
	if updates != nil {
		var err error
		cleanup, err = r.toolUpdates.subscribe(params.RunID, params.ToolCallID, updates)
		if err != nil {
			return runnerpayload.ToolExecuteResult{}, err
		}
	}
	defer cleanup()

	cleanupHelper, err := r.registerToolModelHelper(ctx, params)
	if err != nil {
		return runnerpayload.ToolExecuteResult{}, err
	}
	defer cleanupHelper()
	toolContext := tools.ToolContextFromContext(ctx)
	if forker, ok := toolContext.MetadataStore.(llmtypes.ConversationForker); ok {
		cleanupForker := r.registerToolForker(params.RunID, params.ToolCallID, params.Name, forker)
		defer cleanupForker()
	}
	var result runnerpayload.ToolExecuteResult
	if err := link.CallTracked(ctx, protocol.MethodToolExecute, params, &result, func(requestID string) {
		r.toolUpdates.setRequestID(params.RunID, params.ToolCallID, requestID)
	}); err != nil {
		var rpcErr *protocol.RPCError
		if errors.As(err, &rpcErr) {
			// Execution failures can still carry a runner-measured completion.
			data, marshalErr := json.Marshal(rpcErr.Data)
			if marshalErr == nil && json.Unmarshal(data, &result) == nil {
				recordToolMetrics(ctx, params.Name, params.Script, result.Metrics)
			}
			return runnerpayload.ToolExecuteResult{}, err
		}
		return runnerpayload.ToolExecuteResult{}, errors.Wrap(err, "runner tool response was not received; execution may have started and side effects are uncertain")
	}
	recordToolMetrics(ctx, params.Name, params.Script, result.Metrics)
	return result, nil
}

// Only the control plane records tool instruments. Missing reports (including
// older runners and interrupted RPCs) must not become fabricated completions.
func recordToolMetrics(
	ctx context.Context,
	name string,
	nested bool,
	metrics *runnerpayload.ToolExecutionMetrics,
) {
	if metrics == nil || metrics.DurationNS < 0 {
		return
	}
	switch metrics.Outcome {
	case "success", "error", "cancelled", "timeout", "blocked":
		telemetry.RecordToolExecution(
			ctx, name, nested, time.Duration(metrics.DurationNS), metrics.Outcome,
		)
	}
}

func (r *Registry) registerToolForker(runID, toolCallID, toolName string, forker llmtypes.ConversationForker) func() {
	key := toolForkKey{runID: strings.TrimSpace(runID), toolCallID: strings.TrimSpace(toolCallID)}
	registration := &toolForkRegistration{forker: forker, toolName: strings.TrimSpace(toolName)}
	r.mu.Lock()
	r.toolForkers[key] = registration
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		if r.toolForkers[key] == registration {
			delete(r.toolForkers, key)
		}
		r.mu.Unlock()
	}
}

func (r *Registry) forkToolConversation(ctx context.Context, runnerID, connectionID string, generation int64, params runnerpayload.ConversationForkParams) (runnerpayload.ConversationForkResult, error) {
	key := toolForkKey{runID: strings.TrimSpace(params.RunID), toolCallID: strings.TrimSpace(params.ToolCallID)}
	r.mu.RLock()
	run := r.runs[key.runID]
	registration := r.toolForkers[key]
	valid := run != nil && run.Status == RunStatusRunning && run.RunnerID == runnerID && run.connectionID == connectionID && run.generation == generation
	if !valid || registration == nil || registration.forker == nil || (registration.ctx != nil && registration.ctx.Err() != nil) {
		r.mu.RUnlock()
		return runnerpayload.ConversationForkResult{}, llmtypes.ErrConversationForkUnavailable
	}
	affinity, _ := r.affinities.get(run.ConversationID)
	r.mu.RUnlock()
	if registration.ctx != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		stop := context.AfterFunc(registration.ctx, cancel)
		defer stop()
		defer cancel()
		if registration.ctx.Err() != nil {
			cancel()
		}
	}
	if registration.toolName != "" {
		ctx = convtypes.ContextWithConversationForkInitiator(ctx, convtypes.ConversationForkInitiator{
			Type:     convtypes.ConversationForkInitiatorTypeExtensionTool,
			ToolName: registration.toolName,
		})
	}
	ctx = conversationmeta.ContextWithConversationForkName(ctx, params.Name)
	ctx = convtypes.ContextWithConversationForkAsChild(ctx, params.AsChild)
	conversationID, err := registration.forker.ForkConversation(ctx)
	if err != nil {
		return runnerpayload.ConversationForkResult{}, err
	}
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return runnerpayload.ConversationForkResult{}, errors.New("live conversation fork returned an empty conversation ID")
	}
	if err := r.BindConversationWithEnvironmentProfile(ctx, conversationID, runnerID, affinity.EnvironmentProfile); err != nil {
		return runnerpayload.ConversationForkResult{}, err
	}
	return runnerpayload.ConversationForkResult{ConversationID: conversationID}, nil
}

// DeliverToolUpdate forwards a generation-fenced transient tool update.
func (r *Registry) DeliverToolUpdate(runnerID, connectionID string, generation int64, params runnerpayload.ToolUpdateParams) error {
	r.mu.Lock()
	entry := r.runners[runnerID]
	run := r.runs[params.RunID]
	valid := entry != nil && entry.ConnectionID == connectionID && entry.Generation == generation && runnerHasActiveRun(entry, params.RunID) && run != nil && run.Status == RunStatusRunning
	if !valid {
		r.mu.Unlock()
		return errors.New("tool update belongs to a stale or inactive run")
	}
	r.mu.Unlock()
	return r.toolUpdates.deliver(params)
}

// CancelRun cancels active runner operations but leaves run.close responsible for releasing the lease.
func (r *Registry) CancelRun(ctx context.Context, runID, reason string) error {
	link, err := r.activeRunLinkAllowCanceled(runID)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.clearRunCodeParentsLocked(runID)
	r.clearRunModelHelpersLocked(runID)
	r.clearRunArtifactToolsLocked(runID)
	// Fence publication before the RPC: a late reload response must not revive
	// a run whose cancellation is already in progress.
	var persistenceErr error
	if run := r.runs[runID]; run != nil && (run.Status == RunStatusOpening || run.Status == RunStatusRunning) {
		run.Status = RunStatusCanceled
		run.UpdatedAt = r.now().UTC()
		persistenceErr = r.persistRunLocked(run)
	}
	r.mu.Unlock()
	if err := link.Call(ctx, protocol.MethodRunCancel, protocol.RunCancelParams{RunID: runID, Reason: reason}, nil); err != nil {
		return err
	}
	return persistenceErr
}

// CloseRun releases one runner lease and records its terminal status.
func (r *Registry) CloseRun(ctx context.Context, runID string, status RunStatus, runErr error) error {
	outcome := llmtypes.NewAgentRunOutcome(runErr, "")
	if outcome.Status != llmtypes.AgentRunStatus(status) {
		switch status {
		case RunStatusSucceeded:
			outcome.Reason = llmtypes.AgentRunReasonCompleted
			outcome.Error = ""
		case RunStatusFailed:
			outcome.Reason = llmtypes.AgentRunReasonError
		case RunStatusCanceled:
			outcome.Reason = llmtypes.AgentRunReasonCanceled
		}
	}
	outcome.Status = llmtypes.AgentRunStatus(status)
	return r.CloseRunWithOutcome(ctx, runID, outcome)
}

// CloseRunWithOutcome releases one runner lease and reports its termination outcome.
func (r *Registry) CloseRunWithOutcome(ctx context.Context, runID string, outcome llmtypes.AgentRunOutcome) error {
	status := RunStatus(outcome.Status)
	message := outcome.Error
	if status != RunStatusSucceeded && status != RunStatusFailed && status != RunStatusCanceled {
		return errors.Errorf("invalid terminal run status %q", status)
	}
	link, err := r.activeRunLinkAllowCanceled(runID)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.clearRunCodeParentsLocked(runID)
	r.clearRunArtifactToolsLocked(runID)
	// Publish the same failure the durable run will retain, rather than sending
	// a successful termination notification before applying the stored failure below.
	if run := r.runs[runID]; run != nil && run.Status == RunStatusFailed {
		outcome = llmtypes.AgentRunOutcome{Status: llmtypes.AgentRunStatusFailed, Reason: llmtypes.AgentRunReasonError, Error: run.Error}
	}
	r.mu.Unlock()
	callErr := link.Call(ctx, protocol.MethodRunClose, protocol.RunCloseParams{RunID: runID, Outcome: &outcome}, nil)
	if remoteRunAlreadyClosed(callErr) {
		callErr = nil
	}
	r.mu.Lock()
	run := r.runs[runID]
	if run == nil {
		r.mu.Unlock()
		return nil
	}
	runner := r.runners[run.RunnerID]
	if runner == nil || !runnerHasActiveRun(runner, runID) {
		r.mu.Unlock()
		return nil
	}
	if run.Status == RunStatusFailed && callErr == nil {
		status = RunStatusFailed
		message = run.Error
	} else if message == "" {
		message = run.Error
	}
	if callErr != nil {
		cleanupMessage := fmt.Sprintf("runner cleanup was not confirmed: %v", callErr)
		if message == "" {
			message = cleanupMessage
		} else {
			message += "; " + cleanupMessage
		}
		status = RunStatusLost
		r.finishRunLocked(runID, status, message, r.now().UTC())
	} else {
		r.finishRunLocked(runID, status, message, r.now().UTC())
	}
	run = r.runs[runID]
	var persistenceErr error
	if run != nil {
		persistenceErr = r.persistRunnerAndRunLocked(r.runners[run.RunnerID], run)
	}
	r.mu.Unlock()
	if persistenceErr != nil {
		return persistenceErr
	}
	return callErr
}

func (r *Registry) closeRunInterruptedDuringOpen(runID string, status RunStatus, message string) error {
	if status != RunStatusFailed && status != RunStatusCanceled {
		return errors.Errorf("run is no longer opening: %s", status)
	}
	summary := fmt.Sprintf("run %s while opening", status)
	cause := errors.New(summary)
	if strings.TrimSpace(message) != "" {
		cause = errors.Wrap(errors.New(message), summary)
	}
	ctx, cancel := context.WithTimeout(context.Background(), openingCleanupTimeout)
	defer cancel()
	if err := r.CloseRun(ctx, runID, status, cause); err != nil {
		return errors.Wrapf(cause, "remote cleanup failed: %v", err)
	}
	return cause
}

// EnvironmentError marks an active run failed after an asynchronous runner notification.
func (r *Registry) EnvironmentError(runnerID, connectionID string, generation int64, params protocol.EnvironmentErrorParams) error {
	r.mu.Lock()
	entry, err := r.currentRunnerLocked(runnerID, connectionID, generation)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	if !runnerHasActiveRun(entry, params.RunID) {
		r.mu.Unlock()
		return errors.New("environment error belongs to another run")
	}
	run := r.runs[params.RunID]
	if run == nil {
		r.mu.Unlock()
		return errors.New("run not found")
	}
	run.Status = RunStatusFailed
	run.Error = params.Message
	r.clearRunCodeParentsLocked(params.RunID)
	r.clearRunArtifactToolsLocked(params.RunID)
	now := r.now().UTC()
	run.UpdatedAt = now
	entry.Status = RunnerStatusBusy
	entry.UpdatedAt = now
	persistErr := r.persistRunnerAndRunLocked(entry, run)
	conversationID := run.ConversationID
	handler := r.onRunFailure
	r.mu.Unlock()
	if handler != nil {
		handler(conversationID)
	}
	return persistErr
}

// SetEnvironmentErrorHandler installs the control-plane cancellation hook for asynchronous runner failures.
func (r *Registry) SetEnvironmentErrorHandler(handler func(conversationID string)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.onRunFailure = handler
	r.mu.Unlock()
}

func (r *Registry) notifyRunFailure(conversationID string) {
	r.mu.RLock()
	handler := r.onRunFailure
	r.mu.RUnlock()
	if handler != nil {
		handler(conversationID)
	}
}

// Runner returns one stable runner snapshot.
func (r *Registry) Runner(id string) (Runner, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry := r.runners[strings.TrimSpace(id)]
	if entry == nil {
		return Runner{}, false
	}
	snapshot := entry.Runner
	snapshot.ActiveRunIDs = append([]string(nil), entry.ActiveRunIDs...)
	return snapshot, true
}

// Runners returns deterministic runner snapshots ordered by stable ID.
func (r *Registry) Runners() []Runner {
	r.mu.RLock()
	result := make([]Runner, 0, len(r.runners))
	for _, entry := range r.runners {
		snapshot := entry.Runner
		snapshot.ActiveRunIDs = append([]string(nil), entry.ActiveRunIDs...)
		result = append(result, snapshot)
	}
	r.mu.RUnlock()
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// Run returns one run snapshot.
func (r *Registry) Run(id string) (Run, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry := r.runs[strings.TrimSpace(id)]
	if entry == nil {
		return Run{}, false
	}
	return entry.Run, true
}

// RemoveRunner deletes an offline stable registration and its run history.
// Conversation records are preserved while concrete runner affinity is cleared.
// The force argument is retained for CLI/API compatibility.
func (r *Registry) RemoveRunner(ctx context.Context, runnerID string, force bool) (RemovalResult, error) {
	if r == nil {
		return RemovalResult{}, errors.New("runner registry is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runnerID = strings.TrimSpace(runnerID)
	if runnerID == "" {
		return RemovalResult{}, errors.New("runner id is required")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return RemovalResult{}, errors.New("runner registry is closed")
	}
	entry := r.runners[runnerID]
	if entry == nil {
		return RemovalResult{}, errors.Wrapf(ErrRunnerNotFound, "runner %s", runnerID)
	}
	if entry.Connected || entry.link != nil {
		return RemovalResult{}, errors.Wrapf(ErrRunnerConnected, "runner %s must be stopped before removal", runnerID)
	}
	if len(runnerActiveRunIDs(entry)) > 0 {
		return RemovalResult{}, errors.Wrapf(ErrRunnerActiveRun, "runner %s", runnerID)
	}

	result := RemovalResult{RunnerID: runnerID}
	if r.persistence != nil {
		persisted, err := r.persistence.RemoveRunner(ctx, runnerID, force)
		if err != nil {
			return RemovalResult{}, err
		}
		result = persisted
	}

	for runID, run := range r.runs {
		if run.RunnerID != runnerID {
			continue
		}
		if r.persistence == nil {
			result.RemovedRuns++
		}
		if r.affinities.activeRun(run.ConversationID) == runID {
			r.affinities.deactivate(run.ConversationID)
		}
		r.clearRunTransientStateLocked(runID)
		delete(r.runs, runID)
	}
	if r.persistence == nil {
		result.RemovedConversationAffinities += r.affinities.removeRunner(runnerID)
	} else {
		r.affinities.removeRunner(runnerID)
	}
	delete(r.byIdentity, entry.identity)
	delete(r.runners, runnerID)
	return result, nil
}

// Close disconnects all live runner generations and stops liveness monitoring.
func (r *Registry) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	now := r.now().UTC()
	links := make([]Link, 0, len(r.runners))
	for _, entry := range r.runners {
		if entry.link != nil {
			links = append(links, entry.link)
			entry.link = nil
		}
		entry.credentialID = ""
		for _, runID := range runnerActiveRunIDs(entry) {
			r.finishRunLocked(runID, RunStatusLost, "server stopped while run was active", now)
		}
		entry.Connected = false
		if entry.Status != RunnerStatusIncompatible {
			entry.Status = RunnerStatusOffline
		}
		entry.ConnectionID = ""
		entry.UpdatedAt = now
		r.logPersistenceError("failed to persist runner shutdown", r.persistRunnerLocked(entry))
	}
	for _, run := range r.runs {
		if run.UpdatedAt.Equal(now) && run.Status == RunStatusLost {
			r.logPersistenceError("failed to persist lost shutdown run", r.persistRunLocked(run))
		}
	}
	r.mu.Unlock()
	r.cancel()

	var firstErr error
	for _, link := range links {
		if err := link.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if r.persistence != nil {
		if err := r.persistence.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (r *Registry) finishOpeningFailure(fence runFence, status RunStatus, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run := r.runs[fence.runID]
	if !runMatchesFence(run, fence) || run.Status != RunStatusOpening {
		return
	}
	r.finishRunLocked(fence.runID, status, message, r.now().UTC())
	if run = r.runs[fence.runID]; run != nil {
		r.logPersistenceError("failed to persist failed opening run", r.persistRunnerAndRunLocked(r.runners[run.RunnerID], run))
	}
}

func (r *Registry) reconcileOpeningFailure(fence runFence, cause error, openRejected bool) error {
	if openRejected {
		r.finishOpeningFailure(fence, RunStatusFailed, errorString(cause))
		return cause
	}

	cleanupConfirmed, cleanupErr := closeRemoteOpeningRun(fence.link, fence.runID)
	if cleanupConfirmed {
		r.finishOpeningFailure(fence, RunStatusFailed, errorString(cause))
		return cause
	}

	message := fmt.Sprintf("%v; runner cleanup was not confirmed: %v", cause, cleanupErr)
	r.finishOpeningFailure(fence, RunStatusLost, message)
	logger.G(r.ctx).
		WithField("runner_id", fence.runnerID).
		WithField("run_id", fence.runID).
		WithField("generation", fence.generation).
		WithError(cleanupErr).
		Warn("runner opening-run cleanup was not confirmed; preserving shared connection")
	return errors.Wrapf(cause, "runner open state is uncertain because cleanup failed: %v", cleanupErr)
}

func runMatchesFence(run *runEntry, fence runFence) bool {
	return run != nil && run.ID == fence.runID && run.RunnerID == fence.runnerID && run.connectionID == fence.connectionID && run.generation == fence.generation
}

func runnerMatchesFence(runner *runnerEntry, fence runFence) bool {
	return runner != nil && runner.ID == fence.runnerID && runner.ConnectionID == fence.connectionID && runner.Generation == fence.generation && runner.link == fence.link
}

func (r *Registry) watchRunLease(owner context.Context, leaseDone <-chan struct{}, fence runFence) {
	select {
	case <-owner.Done():
	case <-leaseDone:
		return
	case <-r.ctx.Done():
		return
	}

	timer := time.NewTimer(r.runLeaseGrace)
	defer timer.Stop()
	select {
	case <-timer.C:
		r.expireRunLease(fence, owner.Err())
	case <-leaseDone:
	case <-r.ctx.Done():
	}
}

func (r *Registry) expireRunLease(fence runFence, cause error) {
	message := "the run ended before the runner received a close request; canceling work and cleaning up"
	if cause != nil {
		message += ": " + cause.Error()
	}
	r.mu.Lock()
	run := r.runs[fence.runID]
	runner := r.runners[fence.runnerID]
	active := runMatchesFence(run, fence) && runnerMatchesFence(runner, fence) && runnerHasActiveRun(runner, fence.runID) && (run.Status == RunStatusOpening || run.Status == RunStatusRunning || run.Status == RunStatusCanceled || run.Status == RunStatusFailed)
	conversationID := ""
	var persistenceErr error
	if active {
		conversationID = run.ConversationID
		run.Status = RunStatusCanceled
		run.Error = message
		run.UpdatedAt = r.now().UTC()
		persistenceErr = r.persistRunLocked(run)
	}
	r.mu.Unlock()
	if !active {
		return
	}
	r.logPersistenceError("failed to persist expired run lease", persistenceErr)

	r.notifyRunFailure(conversationID)
	cleanupCtx, cancel := context.WithTimeout(context.Background(), openingCleanupTimeout)
	_ = fence.link.Call(cleanupCtx, protocol.MethodRunCancel, protocol.RunCancelParams{RunID: fence.runID, Reason: "server run lease expired"}, nil)
	cleanupErr := fence.link.Call(cleanupCtx, protocol.MethodRunClose, protocol.RunCloseParams{RunID: fence.runID}, nil)
	cancel()
	if cleanupErr == nil || remoteRunAlreadyClosed(cleanupErr) {
		r.finishRunForFence(fence, RunStatusCanceled, message)
		return
	}

	message = fmt.Sprintf("%s; runner cleanup was not confirmed: %v", message, cleanupErr)
	r.finishRunForFence(fence, RunStatusLost, message)
	logger.G(r.ctx).
		WithField("runner_id", fence.runnerID).
		WithField("run_id", fence.runID).
		WithField("generation", fence.generation).
		WithError(cleanupErr).
		Warn("runner lease cleanup was not confirmed; preserving shared connection")
}

func (r *Registry) finishRunForFence(fence runFence, status RunStatus, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run := r.runs[fence.runID]
	if !runMatchesFence(run, fence) {
		return
	}
	runner := r.runners[fence.runnerID]
	if !runnerMatchesFence(runner, fence) || !runnerHasActiveRun(runner, fence.runID) {
		return
	}
	r.finishRunLocked(fence.runID, status, message, r.now().UTC())
	r.logPersistenceError("failed to persist terminal fenced run", r.persistRunnerAndRunLocked(runner, run))
}

func closeRemoteOpeningRun(link Link, runID string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), openingCleanupTimeout)
	defer cancel()
	err := link.Call(ctx, protocol.MethodRunClose, protocol.RunCloseParams{RunID: runID}, nil)
	if err == nil {
		return true, nil
	}
	if remoteRunAlreadyClosed(err) {
		return true, err
	}
	return false, err
}

func remoteRunAlreadyClosed(err error) bool {
	var rpcErr *protocol.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrorCodeStale && (rpcErr.Reason() == "" || rpcErr.Reason() == protocol.ErrorReasonRunNotActive)
}

func (r *Registry) finishRunLocked(runID string, status RunStatus, message string, now time.Time) {
	run := r.runs[runID]
	if run == nil {
		return
	}
	if run.leaseCancel != nil {
		run.leaseCancel()
		run.leaseCancel = nil
	}
	run.Status = status
	run.Error = message
	run.UpdatedAt = now
	run.missingHeartbeats = 0
	if _, ok := r.persistence.(manifestStore); ok {
		// Only active runs read it; persistence keeps a copy.
		run.ManifestJSON = ""
	}
	r.affinities.deactivate(run.ConversationID)
	r.clearRunTransientStateLocked(run.ID)
	if runner := r.runners[run.RunnerID]; runner != nil && runnerHasActiveRun(runner, runID) {
		removeRunnerActiveRun(runner, runID)
		switch {
		case !runner.Connected:
			runner.Status = RunnerStatusOffline
		case runner.Status == RunnerStatusError || runner.Status == RunnerStatusIncompatible:
			// Preserve a runner-level failure until a later heartbeat or reconnect
			// explicitly reports that the process is healthy again.
		case len(runnerActiveRunIDs(runner)) > 0:
			runner.Status = RunnerStatusBusy
		default:
			runner.Status = RunnerStatusIdle
		}
		runner.UpdatedAt = now
	}
}

func (r *Registry) clearRunTransientStateLocked(runID string) {
	r.toolUpdates.clearRun(runID)
	r.clearRunCodeParentsLocked(runID)
	r.clearRunModelHelpersLocked(runID)
	r.clearRunArtifactToolsLocked(runID)
}

func (r *Registry) persistRunnerLocked(entry *runnerEntry) error {
	if r.persistence == nil || entry == nil {
		return nil
	}
	return r.persistence.SaveRunner(r.ctx, entry.Runner)
}

func (r *Registry) persistRunLocked(entry *runEntry) error {
	if r.persistence == nil || entry == nil {
		return nil
	}
	return r.persistence.SaveRun(r.ctx, entry.Run)
}

func (r *Registry) persistRunnerAndRunLocked(runner *runnerEntry, run *runEntry) error {
	if r.persistence == nil || runner == nil || run == nil {
		return nil
	}
	return r.persistence.SaveRunnerAndRun(r.ctx, runner.Runner, run.Run)
}

func (r *Registry) persistRunnerAndRunsLocked(runner *runnerEntry, runs []*runEntry) error {
	if r.persistence == nil || runner == nil {
		return nil
	}
	persistedRuns := make([]Run, 0, len(runs))
	for _, run := range runs {
		if run != nil {
			persistedRuns = append(persistedRuns, run.Run)
		}
	}
	return r.persistence.SaveRunnerAndRuns(r.ctx, runner.Runner, persistedRuns)
}

func (r *Registry) logPersistenceError(message string, err error) {
	if err != nil {
		logger.G(r.ctx).WithError(err).Error(message)
	}
}

func (r *Registry) activeRunLinkAllowCanceled(runID string) (Link, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.activeRunLinkLocked(runID, true)
}

func (r *Registry) activeRunLinkLocked(runID string, allowCanceled bool) (Link, error) {
	run := r.runs[strings.TrimSpace(runID)]
	if run == nil {
		return nil, errors.New("run not found")
	}
	if run.Status != RunStatusRunning && run.Status != RunStatusOpening && (!allowCanceled || (run.Status != RunStatusCanceled && run.Status != RunStatusFailed)) {
		return nil, errors.Errorf("run is not active: %s", run.Status)
	}
	if !allowCanceled && (run.reloading || run.codeStopping) {
		return nil, errors.New("run environment is reloading or stopping")
	}
	runner := r.runners[run.RunnerID]
	if runner == nil || !runner.Connected || runner.link == nil || !runnerHasActiveRun(runner, run.ID) {
		return nil, errors.New("runner connection for run is unavailable")
	}
	if runner.ConnectionID != run.connectionID || runner.Generation != run.generation {
		return nil, errors.New("runner connection generation for run is stale")
	}
	return runner.link, nil
}

func (r *Registry) currentRunnerLocked(runnerID, connectionID string, generation int64) (*runnerEntry, error) {
	entry := r.runners[strings.TrimSpace(runnerID)]
	if entry == nil {
		return nil, errors.New("runner not found")
	}
	if !entry.Connected || entry.link == nil || entry.ConnectionID != connectionID || entry.Generation != generation {
		return nil, errors.New("runner connection generation is stale")
	}
	return entry, nil
}

func (r *Registry) monitorLiveness() {
	interval := r.heartbeatInterval
	if interval > r.heartbeatTimeout/2 {
		interval = r.heartbeatTimeout / 2
	}
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			r.expireStaleConnections()
		case <-r.ctx.Done():
			return
		}
	}
}

func (r *Registry) expireStaleConnections() {
	now := r.now().UTC()
	type staleConnection struct {
		runnerID     string
		connectionID string
		generation   int64
		link         Link
	}
	var stale []staleConnection
	r.mu.RLock()
	for _, entry := range r.runners {
		// Before the first heartbeat, cold discovery is guarded by transport liveness.
		if entry.Connected && entry.ready && entry.link != nil && now.Sub(entry.LastHeartbeatAt) > r.heartbeatTimeout {
			stale = append(stale, staleConnection{entry.ID, entry.ConnectionID, entry.Generation, entry.link})
		}
	}
	r.mu.RUnlock()
	for _, connection := range stale {
		r.Detach(connection.runnerID, connection.connectionID, connection.generation, errors.New("runner heartbeat timed out"))
		_ = connection.link.Close()
	}
}

func validateManifest(manifest runnerpayload.Manifest, runnerID string, params protocol.RunOpenParams, generation int64) error {
	if manifest.Capabilities.EnvironmentReload {
		if !params.EnvironmentReload || manifest.EnvironmentRevision <= 0 {
			return errors.New("runner environment reload was not negotiated with a valid revision")
		}
	} else if manifest.EnvironmentRevision != 0 {
		return errors.New("runner environment revision requires reload support")
	}
	var sessionExtensionIDs []string
	if params.SessionExtensions != nil {
		sessionExtensionIDs = params.SessionExtensions.ExtensionIDs
	}
	if !slices.Equal(manifest.SessionExtensionIDs, sessionExtensionIDs) {
		return errors.New("runner manifest session extensions do not match the opened run")
	}
	if manifest.ProtocolVersion != protocol.Version {
		return errors.Errorf("runner manifest uses protocol version %d", manifest.ProtocolVersion)
	}
	if manifest.RunnerID != runnerID || manifest.RunID != params.RunID || manifest.Generation != generation {
		return errors.New("runner manifest identity does not match opened run")
	}
	if strings.TrimSpace(manifest.WorkingDirectory) == "" {
		return errors.New("runner manifest working directory is required")
	}
	if expectedCWD := strings.TrimSpace(params.ExpectedCWD); expectedCWD != "" && manifest.WorkingDirectory != expectedCWD {
		return errors.Errorf("runner manifest working directory %q does not match expected %q", manifest.WorkingDirectory, expectedCWD)
	}
	reserved := make(map[string]struct{}, len(params.ReservedToolNames))
	for _, name := range params.ReservedToolNames {
		reserved[strings.TrimSpace(name)] = struct{}{}
	}
	seen := make(map[string]struct{}, len(manifest.Tools))
	for _, definition := range manifest.Tools {
		name := strings.TrimSpace(definition.Name)
		if name == "" {
			return errors.New("runner manifest contains a tool without a name")
		}
		if _, exists := reserved[name]; exists {
			return errors.Errorf("runner tool %s collides with a reserved server tool", name)
		}
		if definition.Placement != "environment" {
			return errors.Errorf("runner tool %s has invalid placement %q", name, definition.Placement)
		}
		if _, exists := seen[name]; exists {
			return errors.Errorf("runner manifest contains duplicate tool %s", name)
		}
		seen[name] = struct{}{}
	}
	if information := manifest.Config.SystemInformation; information != nil {
		if strings.TrimSpace(information.Platform) == "" {
			return errors.New("runner manifest system information is missing its platform")
		}
		if strings.TrimSpace(information.OSVersion) == "" {
			return errors.New("runner manifest system information is missing its OS version")
		}
		if _, err := time.Parse("2006-01-02", strings.TrimSpace(information.Date)); err != nil {
			return errors.New("runner manifest system information has an invalid date")
		}
	}
	digest, err := runnerpayload.ComputeManifestDigest(manifest)
	if err != nil {
		return err
	}
	if strings.TrimSpace(manifest.Digest) == "" {
		return errors.New("runner manifest digest is required")
	}
	if manifest.Digest != digest {
		return errors.New("runner manifest digest does not match its contents")
	}
	return nil
}

func runnerIdentity(hostInstanceID, workspacePath string) string {
	return strings.TrimSpace(hostInstanceID) + "\x00" + strings.TrimSpace(workspacePath)
}

func randomID(prefix string) (string, error) {
	data := make([]byte, 12)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return strings.TrimSpace(prefix) + "_" + base64.RawURLEncoding.EncodeToString(data), nil
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func decodeParams[T any](params json.RawMessage) (T, error) {
	var value T
	if len(params) == 0 {
		return value, errors.New("rpc params are required")
	}
	if err := json.Unmarshal(params, &value); err != nil {
		return value, err
	}
	return value, nil
}

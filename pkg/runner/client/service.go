package client

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/browser"
	conversationmeta "github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/llm"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"golang.org/x/sync/semaphore"
)

const (
	defaultCleanupTimeout     = 10 * time.Second
	maxToolDisplayOutputBytes = 128 * 1024
)

const toolDisplayOutputTruncationMarker = "\n\n[output truncated for remote display]"

var errNoActiveRun = errors.New("runner has no active run")

// Peer is the symmetric runner connection used for updates and reverse UI calls.
type Peer interface {
	Call(ctx context.Context, method string, params any, result any) error
	Notify(ctx context.Context, method string, params any) error
	NotifyUpdate(method string, params any) error
}

// RuntimeProvider supplies the persistent extension runtime for the bound workspace.
type RuntimeProvider interface {
	RuntimeWithConfigAndCallContext(ctx context.Context, cwd, variant string, config extensions.Config, callContext extensions.ExtensionCallContext) (*extensions.Runtime, error)
}

type runtimeLeaseProvider interface {
	RuntimeWithConfigAndCallContextForLease(ctx, leaseCtx context.Context, cwd, variant string, config extensions.Config, callContext extensions.ExtensionCallContext) (*extensions.Runtime, error)
}

type isolatedRuntimeLeaseProvider interface {
	RuntimeWithConfigAndCallContextForIsolatedLease(ctx, leaseCtx context.Context, cwd, variant string, config extensions.Config, callContext extensions.ExtensionCallContext) (*extensions.Runtime, func() error, error)
}

type attachedRuntimeLeaseProvider interface {
	RuntimeWithAttachmentsForIsolatedLease(ctx, leaseCtx context.Context, cwd string, config extensions.Config, callContext extensions.ExtensionCallContext, attachments []extensions.Attachment) (*extensions.Runtime, func() error, error)
}

type runtimeDiscoveryProvider interface {
	RuntimeForCommandDiscoveryWithConfig(ctx context.Context, cwd, variant string, config extensions.Config) (*extensions.Runtime, error)
}

type isolatedRuntimeDiscoveryProvider interface {
	RuntimeForCommandDiscoveryWithIsolatedLease(ctx context.Context, cwd, variant string, config extensions.Config) (*extensions.Runtime, func() error, error)
}

// ConfigLoader loads runner-owned configuration for an optional conversation profile.
type ConfigLoader func(profile string) (llmtypes.Config, error)

// WorkspaceConfigLoader resolves settings for the canonical execution directory.
type WorkspaceConfigLoader func(cwd, profile string) (llmtypes.Config, error)

// EnvironmentFactory creates one agent environment inside a provisioned execution instance.
type EnvironmentFactory func(workingDirectory string, runtime *extensions.Runtime) agentenv.Environment

// ServiceOptions configures the runner-side request service.
type ServiceOptions struct {
	Browser             browser.Config
	TerminalMaxSessions int
	// ArtifactBaseURL is the runner's control-plane address, not the advertised image host.
	ArtifactBaseURL           string
	RuntimeProvider           RuntimeProvider
	ConfigLoader              ConfigLoader
	WorkspaceConfigLoader     WorkspaceConfigLoader
	ProfileConfigLoader       ProfileConfigLoader
	EnvironmentFactory        EnvironmentFactory
	ExecutionInstanceProvider ExecutionInstanceProvider
	CleanupTimeout            time.Duration
	// SnapshotWaitTimeout optionally bounds admission to the serialized snapshot
	// pipeline. Zero lets the caller's context own the deadline.
	SnapshotWaitTimeout time.Duration
	// RefreshResourceSettings strictly rereads trusted resource settings before
	// an explicit reload, so invalid settings refuse it instead of falling back.
	RefreshResourceSettings func() error
}

// Service handles control-plane requests for one workspace-bound runner process.
type Service struct {
	artifactBaseURL       string
	ctx                   context.Context
	mu                    sync.Mutex
	snapshotGate          *semaphore.Weighted
	workspace             string
	runtimeProvider       RuntimeProvider
	ownedRuntime          *extensions.RuntimeManager
	configLoader          ConfigLoader
	workspaceConfigLoader WorkspaceConfigLoader
	profileConfigLoader   ProfileConfigLoader
	refreshResources      func() error
	environmentFactory    EnvironmentFactory
	instanceProvider      ExecutionInstanceProvider
	browserManager        *browser.Manager
	browserRelays         map[*webBrowserRelay]struct{}
	terminalManagers      map[workspaceTerminalScope]*workspaceTerminalManager
	terminalMaxSessions   int
	cleanupTimeout        time.Duration
	snapshotWaitTimeout   time.Duration
	peer                  Peer
	runnerID              string
	generation            int64
	remoteProfiles        bool
	conversationHierarchy bool
	codeExecution         bool
	runs                  map[string]*activeRun
	backgrounds           map[string]*runnerBackgroundResources
	backgroundRunIDs      map[string]*runnerBackgroundResources
	backgroundLeases      map[string]*runnerBackgroundResources
	backgroundCleanup     map[*runnerBackgroundResources]struct{}
	uiSurfaceLifecycle    atomic.Uint64
	uiSurfaces            map[runnerSurfaceKey]runnerSurfaceSource
	uiCapabilitiesMu      sync.Mutex
	lastManifestDigest    string
	closed                bool
	closeMu               sync.Mutex
	closeOnce             sync.Once
	closeErr              error

	// Opens take a read lock; discards take the write lock through cleanup.
	// Acquire before mu. Shutdown snapshots managers under mu instead of waiting
	// for opens, so it can cancel an in-flight browser startup. Fences use mu to
	// also exclude run admission.
	workspaceSessionsMu          sync.RWMutex
	discardedWorkspaceSessions   map[string]struct{}
	discardedWorkspaceSessionIDs []string
	// Protected by mu: zero deadlines are promoted, nonexpiring sessions.
	workspaceSessionLeases map[string]time.Time
	workspaceSessionsStop  chan struct{}
	workspaceSessionsDone  chan struct{}
}

type activeRun struct {
	openParams           protocol.RunOpenParams
	attachments          map[string]*sessionExtensionTransport
	id                   string
	conversationID       string
	invokedBy            string
	clientCaps           protocol.ClientCapabilities
	codeExecution        bool
	turnTools            agentenv.TurnTools
	browserEnabled       bool
	withheldBrowser      bool // The manifest omits the browser tool that idle probes list; protected by Service.mu.
	config               llmtypes.Config
	runtime              *extensions.Runtime
	instance             ExecutionInstance
	resources            *runnerBackgroundResources
	reloadResources      *runnerBackgroundResources
	environment          agentenv.Environment
	environmentCloseMu   sync.Mutex
	environmentCloseOnce sync.Once
	environmentCloseErr  error
	manifest             runnerpayload.Manifest
	ctx                  context.Context
	cancel               context.CancelFunc
	updates              atomic.Uint64
	ops                  sync.WaitGroup
	environmentOps       sync.WaitGroup
	reloading            bool
	opening              bool
	checkpointed         bool
	agentStarted         bool
	explicitlyCanceled   bool
	closing              bool
	stopping             bool
	cleanupOnce          sync.Once
	cleanupErr           error
}

// NewService creates a runner-side request handler bound to one canonical workspace.
func NewService(parent context.Context, workspace string, options ServiceOptions) (*Service, error) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return nil, errors.New("runner workspace is required")
	}
	workspace = osutil.CanonicalizePath(workspace)
	if parent == nil {
		parent = context.Background()
	}
	service := &Service{
		artifactBaseURL:       options.ArtifactBaseURL,
		ctx:                   parent,
		snapshotGate:          semaphore.NewWeighted(1),
		workspace:             workspace,
		runtimeProvider:       options.RuntimeProvider,
		configLoader:          options.ConfigLoader,
		workspaceConfigLoader: options.WorkspaceConfigLoader,
		profileConfigLoader:   options.ProfileConfigLoader,
		refreshResources:      options.RefreshResourceSettings,
		environmentFactory:    options.EnvironmentFactory,
		instanceProvider:      options.ExecutionInstanceProvider,
		cleanupTimeout:        options.CleanupTimeout,
		snapshotWaitTimeout:   options.SnapshotWaitTimeout,
		runs:                  make(map[string]*activeRun),
		backgrounds:           make(map[string]*runnerBackgroundResources),
		backgroundRunIDs:      make(map[string]*runnerBackgroundResources),
		backgroundLeases:      make(map[string]*runnerBackgroundResources),
		backgroundCleanup:     make(map[*runnerBackgroundResources]struct{}),
	}
	if service.cleanupTimeout <= 0 {
		service.cleanupTimeout = defaultCleanupTimeout
	}
	if service.runtimeProvider == nil {
		service.ownedRuntime = extensions.NewRuntimeManager()
		service.runtimeProvider = service.ownedRuntime
	}
	if service.configLoader == nil {
		service.configLoader = loadRunnerConfig
	}
	if service.environmentFactory == nil {
		service.environmentFactory = func(workingDirectory string, runtime *extensions.Runtime) agentenv.Environment {
			if service.browserManager.Enabled() {
				return agentenv.NewLocalEnvironment(workingDirectory, runtime, tools.NewBrowserTool(service.browserManager))
			}
			return agentenv.NewLocalEnvironment(workingDirectory, runtime)
		}
	}
	if service.instanceProvider == nil {
		provider, err := NewDirectWorkspaceInstanceProvider(workspace)
		if err != nil {
			return nil, err
		}
		service.instanceProvider = provider
	}
	service.browserManager = browser.NewManager(service.ctx, options.Browser)
	service.browserRelays = make(map[*webBrowserRelay]struct{})
	service.terminalManagers = make(map[workspaceTerminalScope]*workspaceTerminalManager)
	service.terminalMaxSessions = options.TerminalMaxSessions
	if service.terminalMaxSessions <= 0 {
		service.terminalMaxSessions = DefaultTerminalMaxSessions
	}
	service.workspaceSessionLeases = make(map[string]time.Time)
	service.workspaceSessionsStop = make(chan struct{})
	service.workspaceSessionsDone = make(chan struct{})
	go service.collectWorkspaceSessions()
	return service, nil
}

func loadRunnerConfig(profile string) (llmtypes.Config, error) {
	return llm.GetConfigFromViperWithEnvironmentProfile(profile)
}

func (s *Service) loadConfig(cwd, modelProfile, environmentProfile string) (llmtypes.Config, error) {
	if s.profileConfigLoader != nil {
		return s.profileConfigLoader(cwd, modelProfile, environmentProfile)
	}
	if s.workspaceConfigLoader != nil {
		return s.workspaceConfigLoader(cwd, environmentProfile)
	}
	return s.configLoader(environmentProfile)
}

// Attach installs the current symmetric connection used by runner-originated calls.
func (s *Service) Attach(peer Peer) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.peer = peer
	s.mu.Unlock()
}

// SetRegistration applies the stable ID and generation returned by runner.register.
func (s *Service) SetRegistration(result protocol.RegisterResult) error {
	if s == nil {
		return errors.New("runner service is required")
	}
	if strings.TrimSpace(result.RunnerID) == "" || result.Generation <= 0 {
		return errors.New("runner registration identity is incomplete")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runs) > 0 {
		return errors.New("cannot replace runner registration during active runs")
	}
	s.runnerID = strings.TrimSpace(result.RunnerID)
	s.generation = result.Generation
	s.remoteProfiles = result.RemoteProfiles
	s.conversationHierarchy = result.ConversationHierarchy
	s.codeExecution = result.CodeExecution
	s.lastManifestDigest = ""
	return nil
}

// HandleRequest implements protocol.RequestHandler for control-plane requests.
func (s *Service) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, *protocol.RPCError) {
	if s == nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInternal, Message: "runner service is unavailable"}
	}
	switch method {
	case protocol.MethodWorkspaceSessionsDiscard:
		value, rpcErr := decodeParams[protocol.WorkspaceSessionsDiscardParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(struct{}{}, s.discardWorkspaceSessions(value.ConversationID))
	case protocol.MethodWorkspaceSessionsHeartbeat:
		value, rpcErr := decodeParams[protocol.WorkspaceSessionsHeartbeatParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(struct{}{}, s.heartbeatWorkspaceSessions(value.ConversationID))
	case protocol.MethodWorkspaceBrowserOpen, protocol.MethodWorkspaceBrowserConnect,
		protocol.MethodWorkspaceBrowserStop, protocol.MethodWorkspaceBrowserAsset:
		return s.handleBrowserRequest(ctx, method, params)
	case protocol.MethodSessionExtensionFrame:
		value, rpcErr := decodeParams[protocol.ExtensionFrame](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(struct{}{}, s.receiveExtensionFrame(value))
	case protocol.MethodRunOpen:
		value, rpcErr := decodeParams[protocol.RunOpenParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.openRun(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodRunReload:
		value, rpcErr := decodeParams[protocol.RunReloadParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.reloadRun(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodRunClose:
		value, rpcErr := decodeParams[protocol.RunCloseParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(nil, s.closeRunWithOutcome(ctx, value.RunID, value.Outcome))
	case protocol.MethodRunCancel:
		value, rpcErr := decodeParams[protocol.RunCancelParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(nil, s.cancelRun(ctx, value.RunID))
	case protocol.MethodUISurfaceInvalidate:
		value, rpcErr := decodeParams[runnerpayload.UISurfaceInvalidateParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		s.invalidateUISurface(value)
		return nil, nil
	case protocol.MethodUISurfaceInput:
		value, rpcErr := decodeParams[runnerpayload.UISurfaceInputParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(nil, s.notifySurfaceInput(ctx, value))
	case protocol.MethodUISurfaceResize:
		value, rpcErr := decodeParams[runnerpayload.UISurfaceResizeParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(nil, s.notifySurfaceResize(ctx, value))
	case protocol.MethodCommandExecute:
		value, rpcErr := decodeParams[runnerpayload.CommandExecuteParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.executeCommand(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodShortcutExecute:
		value, rpcErr := decodeParams[runnerpayload.ShortcutExecuteParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.executeShortcut(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodLifecycleDispatch:
		value, rpcErr := decodeParams[runnerpayload.LifecycleDispatchParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.dispatchLifecycle(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodToolExecute:
		value, rpcErr := decodeParams[runnerpayload.ToolExecuteParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.executeTool(ctx, value)
		response, rpcErr := rpcResult(result, err)
		if rpcErr != nil && result.Metrics != nil {
			rpcErr.Data = map[string]any{
				"reason":  rpcErr.Reason(),
				"metrics": result.Metrics,
			}
		}
		return response, rpcErr
	case protocol.MethodWorkspaceGitDiff:
		value, rpcErr := decodeParams[protocol.WorkspaceGitDiffParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.workspaceGitDiff(ctx, value.CWD)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceGitPrepare:
		value, rpcErr := decodeParams[protocol.WorkspaceGitDiffParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.prepareWorkspaceCommit(ctx, value.CWD)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceGitCommit:
		value, rpcErr := decodeParams[protocol.WorkspaceGitCommitParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if err := value.Validate(); err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
		}
		result, err := s.commitWorkspace(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceInspect:
		value, rpcErr := decodeParams[protocol.WorkspaceInspectParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if err := value.Validate(); err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
		}
		result, err := s.inspectWorkspace(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceMessageHistory:
		value, rpcErr := decodeParams[protocol.WorkspaceMessageHistoryParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.workspaceMessageHistory(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceDiscover:
		value, rpcErr := decodeParams[protocol.WorkspaceDiscoverParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		manifest, err := s.ProbeManifestForProfile(ctx, value.CWD, value.Profile, value.EnvironmentProfile, value.Options)
		if err != nil {
			return rpcResult(nil, err)
		}
		digest, err := runnerpayload.ComputeDiscoveryDigest(manifest)
		return rpcResult(runnerpayload.WorkspaceDiscoverResult{
			WorkspaceDiscoverResult: protocol.WorkspaceDiscoverResult{
				CWD: manifest.WorkingDirectory, EnvironmentProfile: normalizeEnvironmentProfile(value.EnvironmentProfile),
				Digest: digest, Commands: manifest.Commands, Shortcuts: manifest.Shortcuts, ExtensionCount: manifest.ExtensionCount,
			},
			Profiles: manifest.Profiles,
		}, err)
	case protocol.MethodWorkspaceInventory:
		value, rpcErr := decodeParams[protocol.WorkspaceInventoryParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if err := value.Validate(); err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
		}
		result, err := s.workspaceInventory(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspacePanelTemplates:
		value, rpcErr := decodeParams[runnerpayload.WorkspacePanelTemplatesParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.workspacePanelTemplates(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceCWDHints:
		value, rpcErr := decodeParams[protocol.WorkspaceCWDHintsParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.workspaceCWDHints(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceTerminalOpen:
		value, rpcErr := decodeParams[protocol.WorkspaceTerminalOpenParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.openWorkspaceTerminal(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceTerminalRead:
		value, rpcErr := decodeParams[protocol.WorkspaceTerminalReadParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		result, err := s.readWorkspaceTerminal(ctx, value)
		return rpcResult(result, err)
	case protocol.MethodWorkspaceTerminalClose:
		value, rpcErr := decodeParams[protocol.WorkspaceTerminalCloseParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(nil, s.closeWorkspaceTerminal(ctx, value))
	case protocol.MethodWorkspaceTerminalInput:
		value, rpcErr := decodeParams[protocol.WorkspaceTerminalInputParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(nil, s.writeWorkspaceTerminal(ctx, value))
	case protocol.MethodWorkspaceTerminalResize:
		value, rpcErr := decodeParams[protocol.WorkspaceTerminalResizeParams](params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return rpcResult(nil, s.resizeWorkspaceTerminal(value))
	default:
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeMethodNotFound, Message: "runner request method not found"}
	}
}

// HandleNotification implements protocol.NotificationHandler for client UI events.
func (s *Service) HandleNotification(ctx context.Context, method string, params json.RawMessage) {
	var err error
	var runID string
	switch method {
	case protocol.MethodUISurfaceInput:
		var value runnerpayload.UISurfaceInputParams
		if json.Unmarshal(params, &value) == nil {
			runID = value.RunID
			err = s.notifySurfaceInput(ctx, value)
		}
	case protocol.MethodUISurfaceResize:
		var value runnerpayload.UISurfaceResizeParams
		if json.Unmarshal(params, &value) == nil {
			runID = value.RunID
			err = s.notifySurfaceResize(ctx, value)
		}
	}
	if err != nil {
		s.reportEnvironmentError(ctx, runID, err)
	}
}

func (s *Service) openRun(ctx context.Context, params protocol.RunOpenParams) (result runnerpayload.Manifest, runErr error) {
	if err := params.Validate(); err != nil {
		return runnerpayload.Manifest{}, err
	}
	if params.Reload && params.SessionExtensions != nil {
		return runnerpayload.Manifest{}, errors.New("cannot reload SDK-attached session extensions; reload them through the SDK client")
	}
	variant := normalizeEnvironmentProfile(params.Agent.EnvironmentProfile)
	logCtx := s.decorateRunLogContext(ctx, params.RunID, params.ConversationID)
	startedAt := time.Now()
	logger.G(logCtx).WithFields(map[string]any{
		"provider":            params.Agent.Provider,
		"model":               params.Agent.Model,
		"profile":             params.Agent.Profile,
		"environment_profile": params.Agent.EnvironmentProfile,
		"recipe":              params.Agent.RecipeName,
		"invoked_by":          firstNonEmpty(params.Agent.InvokedBy, "main"),
	}).Info("opening runner run")
	defer func() {
		log := logger.G(logCtx).WithField("duration", time.Since(startedAt))
		if runErr != nil {
			log.WithError(runErr).Warn("failed to open runner run")
			return
		}
		log.WithFields(map[string]any{
			"manifest_digest":   result.Digest,
			"working_directory": result.WorkingDirectory,
		}).Info("runner run opened")
	}()
	resolvedRequestedCWD, err := s.instanceProvider.ResolveWorkingDirectory(ctx, params.CWD)
	if err != nil {
		return runnerpayload.Manifest{}, errors.Wrap(err, "failed to resolve requested runner working directory")
	}
	resolvedRequestedCWD = strings.TrimSpace(resolvedRequestedCWD)
	if resolvedRequestedCWD == "" {
		return runnerpayload.Manifest{}, errors.New("runner execution instance provider resolved an empty working directory")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("runner service is closed")
	}
	if _, discarded := s.discardedWorkspaceSessions[params.ConversationID]; discarded {
		s.mu.Unlock()
		return runnerpayload.Manifest{}, errWorkspaceSessionDiscarded
	}
	if s.runnerID == "" || s.generation <= 0 {
		s.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("runner has not completed registration")
	}
	if _, exists := s.runs[params.RunID]; exists {
		s.mu.Unlock()
		return runnerpayload.Manifest{}, errors.Errorf("runner already has run %s", params.RunID)
	}
	for _, active := range s.runs {
		if active.conversationID == params.ConversationID {
			s.mu.Unlock()
			return runnerpayload.Manifest{}, errors.Errorf("conversation already has active run %s", active.id)
		}
	}
	resources := s.backgrounds[params.ConversationID]
	if params.Reload && resources != nil {
		s.mu.Unlock()
		return runnerpayload.Manifest{}, errors.New("cannot reload while background workers are retained; release background leases first")
	}
	var movedResources *runnerBackgroundResources
	if resources != nil {
		if resources.attachedRunID != "" {
			s.mu.Unlock()
			return runnerpayload.Manifest{}, errors.Errorf("conversation already has attached background run %s", resources.attachedRunID)
		}
		// A metadata-only move can change the saved directory without contacting
		// this runner. Only the server's matching ExpectedCWD authorizes replacing
		// idle resources; an ordinary request cannot discard another workspace.
		if resolvedRequestedCWD != resources.workingDirectory && strings.TrimSpace(params.ExpectedCWD) == resolvedRequestedCWD {
			for leaseID := range resources.leases {
				s.removeBackgroundLeaseLocked(resources, leaseID)
			}
			s.detachBackgroundResourcesIfUnusedLocked(resources)
			movedResources, resources = resources, nil
		}
	}
	if resources != nil {
		if params.SessionExtensions != nil || resources.runtime.HasSessionExtensions() {
			s.mu.Unlock()
			return runnerpayload.Manifest{}, errors.New("cannot reattach session extensions to retained background resources; release background leases first")
		}
		if resources.variant != variant {
			s.mu.Unlock()
			return runnerpayload.Manifest{}, errors.Errorf("background resources use runner profile %q, not %q", firstNonEmpty(resources.variant, "default"), firstNonEmpty(variant, "default"))
		}
		if resolvedRequestedCWD != resources.workingDirectory {
			s.mu.Unlock()
			return runnerpayload.Manifest{}, errors.Errorf("conversation is bound to working directory %q, not %q", resources.workingDirectory, resolvedRequestedCWD)
		}
		if expectedCWD := strings.TrimSpace(params.ExpectedCWD); expectedCWD != "" && expectedCWD != resources.workingDirectory {
			s.mu.Unlock()
			return runnerpayload.Manifest{}, errors.Errorf("conversation is bound to working directory %q, not %q", expectedCWD, resources.workingDirectory)
		}
		resources.attachedRunID = params.RunID
		resources.lastRunID = params.RunID
		resources.runIDs[params.RunID] = struct{}{}
		resources.clientCaps = mergePersistentClientCapabilities(resources.clientCaps, params.ClientCapabilities)
		s.backgroundRunIDs[params.RunID] = resources
	}
	runCtx, cancel := context.WithCancel(s.ctx)
	run := &activeRun{
		openParams:     params,
		id:             params.RunID,
		conversationID: params.ConversationID,
		invokedBy:      firstNonEmpty(params.Agent.InvokedBy, "main"),
		clientCaps:     params.ClientCapabilities,
		codeExecution:  params.CodeExecution,
		browserEnabled: params.BrowserEnabled,
		resources:      resources,
		ctx:            runCtx,
		cancel:         cancel,
		opening:        true,
	}
	if resources != nil {
		run.runtime = resources.runtime
		run.instance = resources.instance
	}
	run.ops.Add(1)
	defer run.ops.Done()
	s.runs[run.id] = run
	runnerID := s.runnerID
	generation := s.generation
	s.mu.Unlock()

	operationCtx, finishOperation := runOperationContext(ctx, run)
	defer finishOperation()
	operationCtx = s.decorateRunContext(operationCtx, run.id, run.conversationID)
	if movedResources != nil {
		if err := s.closeBackgroundResources(context.WithoutCancel(operationCtx), movedResources); err != nil {
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.Wrap(err, "failed to close background resources from the previous working directory")
		}
	}
	if err := s.lockSnapshot(operationCtx); err != nil {
		s.failOpen(run)
		return runnerpayload.Manifest{}, err
	}
	defer s.unlockSnapshot()
	if resources == nil {
		instance, err := s.instanceProvider.Create(operationCtx, ExecutionInstanceSpec{
			RunID:          params.RunID,
			ConversationID: params.ConversationID,
			CWD:            resolvedRequestedCWD,
		})
		if err != nil {
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.Wrap(err, "failed to create runner execution instance")
		}
		if instance == nil {
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.New("runner execution instance provider returned nil")
		}
		workingDirectory := strings.TrimSpace(instance.WorkingDirectory())
		if workingDirectory == "" {
			_ = runBoundedCleanup(operationCtx, s.cleanupTimeout, "runner execution instance", instance.Close)
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.New("runner execution instance returned an empty working directory")
		}
		if workingDirectory != resolvedRequestedCWD {
			_ = runBoundedCleanup(operationCtx, s.cleanupTimeout, "runner execution instance", instance.Close)
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.Errorf("runner execution instance returned working directory %q, expected %q", workingDirectory, resolvedRequestedCWD)
		}
		if expectedCWD := strings.TrimSpace(params.ExpectedCWD); expectedCWD != "" && workingDirectory != expectedCWD {
			_ = runBoundedCleanup(operationCtx, s.cleanupTimeout, "runner execution instance", instance.Close)
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.Errorf("conversation is bound to working directory %q, not %q", expectedCWD, workingDirectory)
		}
		runtimeLeaseCtx, runtimeLeaseCancel := context.WithCancel(s.ctx)
		resources = &runnerBackgroundResources{
			conversationID:     params.ConversationID,
			variant:            variant,
			workingDirectory:   workingDirectory,
			runtimeLeaseCancel: runtimeLeaseCancel,
			runtimeLeaseCtx:    runtimeLeaseCtx,
			instance:           instance,
			clientCaps:         params.ClientCapabilities,
			attachedRunID:      params.RunID,
			lastRunID:          params.RunID,
			runIDs:             map[string]struct{}{params.RunID: {}},
			leases:             make(map[string]runnerBackgroundLease),
			cleanupDone:        make(chan struct{}),
		}
		s.mu.Lock()
		if s.runs[run.id] != run || run.closing {
			s.mu.Unlock()
			resources.runtimeLeaseCancel()
			_ = runBoundedCleanup(operationCtx, s.cleanupTimeout, "runner execution instance", instance.Close)
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.New("runner run was canceled while opening")
		}
		run.resources = resources
		run.instance = instance
		s.mu.Unlock()
	}
	workingDirectory := resources.workingDirectory

	config, extensionConfig, err := s.loadRunConfig(workingDirectory, params)
	if err != nil {
		s.failOpen(run)
		return runnerpayload.Manifest{}, err
	}
	if params.RequireCheckpoint {
		peer := s.currentPeer()
		if peer == nil {
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.New("saving the conversation before starting work requires an authenticated server connection")
		}
		if err := peer.Call(operationCtx, protocol.MethodRunCheckpoint, protocol.RunCheckpointParams{RunID: run.id, CWD: workingDirectory}, new(struct{})); err != nil {
			s.failOpen(run)
			return runnerpayload.Manifest{}, errors.Wrap(err, "failed to save the conversation before starting extensions")
		}
		s.mu.Lock()
		run.checkpointed = true
		if _, exists := s.workspaceSessionLeases[params.ConversationID]; exists {
			s.workspaceSessionLeases[params.ConversationID] = time.Time{}
		}
		s.mu.Unlock()
		if err := operationCtx.Err(); err != nil {
			s.failOpen(run)
			return runnerpayload.Manifest{}, err
		}
	}

	wireManifest, err := s.initializeRunEnvironment(operationCtx, run, params, config, extensionConfig, runnerID, generation)
	if err == nil && params.Reload {
		// An explicit /reload reports extensions skipped by best-effort startup
		// rather than presenting a partial reload as successful.
		s.mu.Lock()
		runtime := run.runtime
		s.mu.Unlock()
		if initErr := runtime.InitializationError(); initErr != nil {
			err = errors.Wrap(initErr, "failed to reload runner extensions")
		}
	}
	if err == nil {
		err = operationCtx.Err()
	}
	if err != nil {
		s.failOpen(run)
		return runnerpayload.Manifest{}, err
	}

	s.mu.Lock()
	if s.runs[run.id] != run || run.closing {
		s.mu.Unlock()
		s.failOpen(run)
		return runnerpayload.Manifest{}, errors.New("runner run was canceled while opening")
	}
	run.manifest = wireManifest
	s.mu.Unlock()
	if err := s.syncRunUICapabilities(operationCtx, run.id); err != nil {
		s.failOpen(run)
		return runnerpayload.Manifest{}, errors.Wrap(err, "failed to update extension UI capabilities")
	}
	s.mu.Lock()
	if s.runs[run.id] != run || run.closing || run.ctx.Err() != nil {
		s.mu.Unlock()
		s.failOpen(run)
		return runnerpayload.Manifest{}, errors.New("runner run was canceled while opening")
	}
	run.opening = false
	if _, exists := s.workspaceSessionLeases[params.ConversationID]; exists {
		s.workspaceSessionLeases[params.ConversationID] = time.Time{}
	}
	s.activateBackgroundTasksLocked(run)
	if !run.withheldBrowser && params.Project == nil && workingDirectory == s.workspace && params.Agent.Profile == "" && variant == "" && params.Options == nil {
		s.lastManifestDigest = wireManifest.Digest
	}
	s.mu.Unlock()
	return wireManifest, nil
}

// reloadRun keeps the execution instance and run lifetime, replacing only the
// environment after its admitted operations (including code children) settle.
func (s *Service) reloadRun(ctx context.Context, params protocol.RunReloadParams) (result runnerpayload.RunReloadResult, reloadErr error) {
	s.mu.Lock()
	run, err := s.activeRunLocked(params.RunID)
	if err != nil {
		s.mu.Unlock()
		return result, err
	}
	if run.opening || run.closing || run.stopping || run.reloading || run.ctx.Err() != nil {
		s.mu.Unlock()
		return result, errors.New("runner environment is not ready for reload")
	}
	if !run.manifest.Capabilities.EnvironmentReload || params.ExpectedEnvironmentRevision != run.manifest.EnvironmentRevision {
		s.mu.Unlock()
		return result, errors.New("runner environment reload requires the current negotiated revision")
	}
	if run.openParams.SessionExtensions != nil || run.runtime.HasSessionExtensions() {
		s.mu.Unlock()
		return runnerpayload.RunReloadResult{Refusal: "cannot reload SDK-attached session extensions; reload them through the SDK client"}, nil
	}
	if len(run.resources.leases) > 0 {
		s.mu.Unlock()
		return runnerpayload.RunReloadResult{Refusal: "cannot reload while background workers are retained; release background leases first"}, nil
	}
	if run.runtime != nil && run.resources.runtimeRelease == nil {
		s.mu.Unlock()
		return runnerpayload.RunReloadResult{Refusal: "runner runtime provider does not support fresh isolated extensions for reload"}, nil
	}
	run.reloading = true
	run.ops.Add(1)
	s.mu.Unlock()
	// Any error from here stops the run. Until the old environment is closed,
	// only cancellation may return one; other failures must be refusals.
	defer func() {
		s.mu.Lock()
		if reloadErr != nil {
			run.stopping = true
			run.cancel()
		}
		run.reloading = false
		run.reloadResources = nil
		s.mu.Unlock()
		run.ops.Done()
	}()
	operationCtx, finish := runOperationContext(ctx, run)
	defer finish()
	operationCtx = s.decorateRunContext(operationCtx, run.id, run.conversationID)
	drained := make(chan struct{})
	go func() {
		run.environmentOps.Wait()
		close(drained)
	}()
	select {
	case <-operationCtx.Done():
		return result, operationCtx.Err()
	case <-drained:
	}
	if err := s.lockSnapshot(operationCtx); err != nil {
		if operationCtx.Err() != nil {
			return result, err
		}
		return runnerpayload.RunReloadResult{Refusal: err.Error()}, nil
	}
	defer s.unlockSnapshot()

	s.mu.Lock()
	openParams := run.openParams
	openParams.Reload = true
	previous := run.config
	openParams.Agent.RecipeName = previous.RecipeName
	resources := run.resources
	runnerID, generation := s.runnerID, s.generation
	s.mu.Unlock()
	if s.refreshResources != nil {
		if err := s.refreshResources(); err != nil {
			return runnerpayload.RunReloadResult{Refusal: errors.Wrap(err, "failed to load runner configuration").Error()}, nil
		}
	}
	config, extensionConfig, err := s.loadRunConfig(resources.workingDirectory, openParams)
	if err != nil {
		return runnerpayload.RunReloadResult{Refusal: err.Error()}, nil
	}
	if previous.RecipeToolRestriction {
		config.AllowedTools = slices.Clone(previous.AllowedTools)
		config.RecipeToolRestriction = true
	}
	if err := operationCtx.Err(); err != nil {
		return result, err
	}
	// Nothing below this point is reversible. Any failure fences the run rather
	// than admitting work against the already-closed previous environment.
	if err := s.closeRunEnvironment(operationCtx, run); err != nil {
		return result, errors.Wrap(err, "failed to close environment for reload")
	}
	if err := s.closeBackgroundRuntime(operationCtx, resources); err != nil {
		return result, errors.Wrap(err, "failed to close extensions for reload")
	}
	s.mu.Lock()
	s.clearRunSurfacesLocked(run.id)
	s.mu.Unlock()
	leaseCtx, leaseCancel := context.WithCancel(s.ctx)
	candidate := &activeRun{
		id: run.id, conversationID: run.conversationID, invokedBy: run.invokedBy,
		resources: &runnerBackgroundResources{
			conversationID: run.conversationID, variant: resources.variant, workingDirectory: resources.workingDirectory,
			runtimeLeaseCtx: leaseCtx, runtimeLeaseCancel: leaseCancel, clientCaps: run.clientCaps,
			attachedRunID: run.id, lastRunID: run.id, runIDs: map[string]struct{}{run.id: {}},
			leases: make(map[string]runnerBackgroundLease), cleanupDone: make(chan struct{}),
		},
	}
	// The old resources retain ownership of the instance until commit. A canceled
	// or failed staged open can therefore only clean up its own new resources.
	committed := false
	defer func() {
		if !committed {
			s.mu.Lock()
			run.stopping = true
			run.cancel()
			s.revokeBackgroundTasksLocked(run, true)
			s.mu.Unlock()
			reloadErr = combineCleanupErrors(reloadErr, s.closeRunEnvironment(operationCtx, candidate))
			reloadErr = combineCleanupErrors(reloadErr, s.closeBackgroundResources(operationCtx, candidate.resources))
		}
	}()
	s.mu.Lock()
	run.reloadResources = candidate.resources
	s.mu.Unlock()
	operationCtx = context.WithValue(operationCtx, reloadResourcesContextKey{}, candidate.resources)
	manifest, err := s.initializeRunEnvironment(operationCtx, candidate, openParams, config, extensionConfig, runnerID, generation)
	if err != nil {
		return result, err
	}
	// As at ordinary startup, extensions that fail to start are skipped. The old
	// ones are already closed, so report the failures instead of stopping the run.
	var warning string
	if initErr := candidate.runtime.InitializationError(); initErr != nil {
		warning = initErr.Error()
	}
	if err := candidate.runtime.UpdateUICapabilities(operationCtx, extensions.ExtensionUIHostCapabilities{
		Widgets: run.clientCaps.PersistentWidgets, Surfaces: run.clientCaps.PersistentSurfaces, Transcript: run.clientCaps.PersistentSurfaces,
	}); err != nil {
		return result, errors.Wrap(err, "failed to update reloaded extension UI capabilities")
	}
	manifest.EnvironmentRevision = params.ExpectedEnvironmentRevision + 1
	run.environmentCloseMu.Lock()
	defer run.environmentCloseMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[run.id] != run || run.closing || run.stopping || run.ctx.Err() != nil || operationCtx.Err() != nil {
		return result, errors.New("runner run was canceled while reloading")
	}
	candidate.resources.instance = resources.instance
	resources.instance = nil
	// Released leases can leave idle routing entries while their run is attached.
	if s.backgrounds[run.conversationID] == resources {
		delete(s.backgrounds, run.conversationID)
	}
	for runID := range resources.runIDs {
		if s.backgroundRunIDs[runID] == resources {
			delete(s.backgroundRunIDs, runID)
		}
	}
	run.resources = candidate.resources
	run.environment = candidate.environment
	run.environmentCloseOnce = sync.Once{}
	run.environmentCloseErr = nil
	run.runtime = candidate.runtime
	run.config = candidate.config
	run.manifest = manifest
	run.withheldBrowser = candidate.withheldBrowser
	run.turnTools = nil
	s.activateBackgroundTasksLocked(run)
	if !run.withheldBrowser && resources.workingDirectory == s.workspace && openParams.Agent.Profile == "" && resources.variant == "" && openParams.Options == nil {
		s.lastManifestDigest = manifest.Digest
	}
	committed = true
	return runnerpayload.RunReloadResult{Manifest: manifest, Warning: warning}, nil
}

func (s *Service) loadRunConfig(workingDirectory string, params protocol.RunOpenParams) (llmtypes.Config, extensions.Config, error) {
	profile := params.Agent.Profile
	if params.ConfigProfile != nil {
		profile = *params.ConfigProfile
	}
	config, err := s.loadConfig(workingDirectory, profile, params.Agent.EnvironmentProfile)
	if err != nil {
		return config, extensions.Config{}, errors.Wrap(err, "failed to load runner configuration")
	}
	config, err = llmtypes.ApplyEnvironmentOptions(config, params.Options)
	if err != nil {
		return config, extensions.Config{}, errors.Wrap(err, "invalid runner execution options")
	}
	if params.ToolMode != nil {
		config.ToolMode = *params.ToolMode
	}
	config.WorkingDirectory = workingDirectory
	config.Provider = params.Agent.Provider
	config.Model = params.Agent.Model
	config.Profile = params.Agent.Profile
	config.RecipeName = params.Agent.RecipeName
	settleCodeMode(&config)
	if !params.CodeExecution {
		if config.CodeMode == "only" {
			return config, extensions.Config{}, errors.New("code_mode only requires code execution support from the daemon; upgrade the daemon or use code_mode on/off")
		}
		config.CodeMode = ""
	}
	extensionConfig, err := extensions.LoadConfigFromSettings(config.ExtensionSettings)
	if err != nil {
		return config, extensionConfig, errors.Wrap(err, "failed to load runner extension configuration")
	}
	if params.SessionExtensions != nil && !extensionConfig.Enabled {
		return config, extensionConfig, errors.New("session extensions are disabled by runner extension policy")
	}
	if params.Reload && extensionConfig.Enabled {
		if _, ok := s.runtimeProvider.(isolatedRuntimeLeaseProvider); !ok {
			return config, extensionConfig, errors.New("runner runtime provider does not support fresh isolated extensions for reload")
		}
	}
	return config, extensionConfig, nil
}

// initializeRunEnvironment is shared by run.open and a staged run.reload. The
// caller owns cleanup of everything attached to run, including partial opens.
func (s *Service) initializeRunEnvironment(ctx context.Context, run *activeRun, params protocol.RunOpenParams, config llmtypes.Config, extensionConfig extensions.Config, runnerID string, generation int64) (runnerpayload.Manifest, error) {
	resources := run.resources
	workingDirectory := resources.workingDirectory
	callContext := extensions.ExtensionCallContext{
		ConversationID: run.conversationID,
		UIScopeID:      run.conversationID,
		CWD:            workingDirectory,
		Provider:       config.Provider,
		Model:          config.Model,
		Profile:        config.Profile,
		RecipeName:     config.RecipeName,
		InvokedBy:      run.invokedBy,
	}
	runtime := resources.runtime
	if runtime != nil && !extensionConfig.Enabled {
		return runnerpayload.Manifest{}, errors.New("cannot disable extensions while conversation background resources are retained; release background leases first")
	}
	if runtime != nil && !reflect.DeepEqual(resources.runtimeConfig, extensionConfig) {
		return runnerpayload.Manifest{}, errors.New("cannot change extension settings while conversation background resources are retained; release background leases first")
	}
	if runtime == nil && extensionConfig.Enabled {
		var runtimeRelease func() error
		var err error
		runtimeLeaseCtx := resources.runtimeLeaseCtx
		if runtimeLeaseCtx == nil {
			runtimeLeaseCtx = s.ctx
		}
		if params.SessionExtensions != nil {
			provider, ok := s.runtimeProvider.(attachedRuntimeLeaseProvider)
			if !ok {
				return runnerpayload.Manifest{}, errors.New("runner runtime provider does not support isolated session extensions")
			}
			attachments, attachErr := s.attachSessionExtensions(run, *params.SessionExtensions)
			if attachErr != nil {
				return runnerpayload.Manifest{}, attachErr
			}
			runtime, runtimeRelease, err = provider.RuntimeWithAttachmentsForIsolatedLease(ctx, runtimeLeaseCtx, workingDirectory, extensionConfig, callContext, attachments)
		} else if provider, ok := s.runtimeProvider.(isolatedRuntimeLeaseProvider); ok {
			runtime, runtimeRelease, err = provider.RuntimeWithConfigAndCallContextForIsolatedLease(ctx, runtimeLeaseCtx, workingDirectory, resources.variant, extensionConfig, callContext)
		} else if provider, ok := s.runtimeProvider.(runtimeLeaseProvider); ok {
			runtime, err = provider.RuntimeWithConfigAndCallContextForLease(ctx, runtimeLeaseCtx, workingDirectory, resources.variant, extensionConfig, callContext)
		} else {
			runtime, err = s.runtimeProvider.RuntimeWithConfigAndCallContext(ctx, workingDirectory, resources.variant, extensionConfig, callContext)
		}
		resources.runtime = runtime
		resources.runtimeConfig = extensionConfig
		resources.runtimeRelease = runtimeRelease
		if err != nil {
			return runnerpayload.Manifest{}, errors.Wrap(err, "failed to initialize runner extensions")
		}
	}
	config.Extensions = runtime
	s.mu.Lock()
	run.config = config
	run.runtime = runtime
	s.mu.Unlock()
	environment := s.environmentFactory(workingDirectory, runtime)
	if environment == nil {
		return runnerpayload.Manifest{}, errors.New("runner environment factory returned nil")
	}
	run.environmentCloseMu.Lock()
	run.environment = environment
	run.environmentCloseMu.Unlock()
	spec := agentenv.RunSpec{
		ConversationID: run.conversationID,
		Config:         config,
		InvokedBy:      run.invokedBy,
	}
	if params.Project != nil {
		spec.Tools = tools.ProjectTools(*params.Project, s.browserManager, runtime.PanelTemplates())
	}
	localManifest, err := environment.Open(ctx, spec)
	if err != nil {
		return runnerpayload.Manifest{}, errors.Wrap(err, "failed to open runner environment")
	}
	withheldBrowser := false
	if !params.BrowserEnabled {
		// Without the server's grant the run never sees the browser, so every digest of its manifest agrees.
		visibleTools := slices.DeleteFunc(slices.Clone(localManifest.Tools), func(tool agentenv.ToolDefinition) bool {
			return tool.Name == "browser"
		})
		withheldBrowser = len(visibleTools) != len(localManifest.Tools)
		localManifest.Tools = visibleTools
	}
	s.mu.Lock()
	run.withheldBrowser = withheldBrowser
	s.mu.Unlock()
	manifest, err := buildWireManifest(localManifest, config, runtime, runnerID, run.id, generation, params.ReservedToolNames)
	if err != nil {
		return runnerpayload.Manifest{}, err
	}
	if params.SessionExtensions != nil {
		manifest.SessionExtensionIDs = append([]string(nil), params.SessionExtensions.ExtensionIDs...)
	}
	if params.EnvironmentReload {
		manifest.Capabilities.EnvironmentReload = true
		manifest.EnvironmentRevision = 1
	}
	manifest.Capabilities.ScriptToolCalls = params.ScriptToolCalls
	manifest.Digest, err = runnerpayload.ComputeManifestDigest(manifest)
	return manifest, err
}

func (s *Service) closeProbeResources(ctx context.Context, environment agentenv.Environment, instance ExecutionInstance, cause error) error {
	cleanupErr := closeExecutionResources(ctx, s.cleanupTimeout, environment, instance)
	switch {
	case cause == nil && cleanupErr == nil:
		return nil
	case cause == nil:
		return errors.Wrap(cleanupErr, "failed to clean up runner manifest probe resources")
	case cleanupErr == nil:
		return cause
	default:
		return errors.Wrapf(cause, "runner manifest probe cleanup also failed: %v", cleanupErr)
	}
}

func (s *Service) failOpen(run *activeRun) {
	if run == nil {
		return
	}
	logCtx := s.decorateRunLogContext(s.ctx, run.id, run.conversationID)
	defer s.closeRunAttachments(run)
	run.cancel()
	if err := s.closeRunEnvironment(context.Background(), run); err != nil {
		logger.G(logCtx).WithError(err).Warn("failed to close runner environment after open failure")
	}
	s.mu.Lock()
	run.closing = true
	s.clearRunSurfacesLocked(run.id)
	s.revokeBackgroundTasksLocked(run, true)
	resources := run.resources
	cleanup := false
	if resources != nil && resources.attachedRunID == run.id {
		resources.attachedRunID = ""
		cleanup = s.detachBackgroundResourcesIfUnusedLocked(resources)
	}
	s.mu.Unlock()
	if cleanup {
		if err := s.closeBackgroundResources(context.Background(), resources); err != nil {
			logger.G(logCtx).WithError(err).Warn("failed to close runner background resources after open failure")
		}
	}
	s.mu.Lock()
	if s.runs[run.id] == run {
		delete(s.runs, run.id)
	}
	s.mu.Unlock()
}

func (s *Service) closeRunEnvironment(ctx context.Context, run *activeRun) error {
	if run == nil {
		return nil
	}
	run.environmentCloseMu.Lock()
	defer run.environmentCloseMu.Unlock()
	if run.environment == nil {
		return nil
	}
	run.environmentCloseOnce.Do(func() {
		run.environmentCloseErr = runBoundedCleanup(ctx, s.cleanupTimeout, "runner environment", run.environment.Close)
	})
	return run.environmentCloseErr
}

func (s *Service) cancelRun(ctx context.Context, runID string) error {
	s.mu.Lock()
	run, err := s.activeRunLocked(runID)
	conversationID := ""
	if err == nil {
		conversationID = run.conversationID
		run.explicitlyCanceled = true
		run.stopping = true
		run.cancel()
		s.clearRunSurfacesLocked(run.id)
		s.revokeBackgroundTasksLocked(run, false)
	}
	s.mu.Unlock()
	if err == nil {
		logger.G(s.decorateRunLogContext(ctx, runID, conversationID)).Info("runner run cancellation requested")
	}
	return err
}

func (s *Service) closeRun(ctx context.Context, runID string) error {
	return s.closeRunWithOutcome(ctx, runID, nil)
}

func (s *Service) closeRunWithOutcome(ctx context.Context, runID string, outcome *llmtypes.AgentRunOutcome) error {
	s.mu.Lock()
	run, err := s.activeRunLocked(runID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	return s.closeActiveRun(ctx, run, outcome)
}

func (s *Service) closeActiveRun(ctx context.Context, run *activeRun, outcome *llmtypes.AgentRunOutcome) error {
	if run == nil {
		return nil
	}
	run.cleanupOnce.Do(func() {
		defer s.closeRunAttachments(run)
		logCtx := s.decorateRunLogContext(ctx, run.id, run.conversationID)
		startedAt := time.Now()
		logger.G(logCtx).Info("closing runner run")
		defer func() {
			log := logger.G(logCtx).WithField("duration", time.Since(startedAt))
			if run.cleanupErr != nil {
				log.WithError(run.cleanupErr).Warn("runner run closed with cleanup errors")
				return
			}
			log.Info("runner run closed")
		}()

		s.mu.Lock()
		s.revokeBackgroundTasksLocked(run, true)
		s.clearRunSurfacesLocked(run.id)
		run.closing = true
		run.stopping = true
		terminal := llmtypes.NewAgentRunOutcome(nil, "")
		if outcome != nil {
			terminal = *outcome
		} else if run.explicitlyCanceled {
			terminal = llmtypes.NewAgentRunOutcome(context.Canceled, "")
		}
		// Cancel outstanding work even on success, without changing the outcome.
		run.cancel()
		s.mu.Unlock()

		waitErr := waitForRunOperations(ctx, s.cleanupTimeout, run)
		s.mu.Lock()
		started, runtime := run.agentStarted, run.runtime
		callContext := extensions.ExtensionCallContext{
			ConversationID: run.conversationID,
			UIScopeID:      run.conversationID,
			CWD:            run.manifest.WorkingDirectory,
			Provider:       run.config.Provider,
			Model:          run.config.Model,
			Profile:        run.config.Profile,
			RecipeName:     run.config.RecipeName,
			InvokedBy:      run.invokedBy,
		}
		s.mu.Unlock()
		if started {
			// Termination notification observers bypass ordinary lifecycle admission, which rejects
			// stopping runs. Plain environment.Close remains silent for reload.
			runtime.DispatchAgentFinished(s.decorateRunContext(ctx, run.id, run.conversationID), callContext, terminal)
		}
		closeErr := s.closeRunEnvironment(ctx, run)
		run.cleanupErr = combineCleanupErrors(waitErr, closeErr)
		if run.runtime.HasSessionExtensions() {
			attachmentErr := run.runtime.CloseSessionExtensions(context.WithoutCancel(ctx))
			run.cleanupErr = combineCleanupErrors(run.cleanupErr, attachmentErr)
		}
		s.mu.Lock()
		resources := run.resources
		cleanup := false
		if resources != nil && resources.attachedRunID == run.id {
			resources.attachedRunID = ""
			cleanup = s.detachBackgroundResourcesIfUnusedLocked(resources)
		}
		s.mu.Unlock()
		if cleanup {
			run.cleanupErr = combineCleanupErrors(run.cleanupErr, s.closeBackgroundResources(ctx, resources))
		}
		s.mu.Lock()
		if s.runs[run.id] == run {
			delete(s.runs, run.id)
		}
		s.mu.Unlock()
	})
	return run.cleanupErr
}

// ProbeManifestDigest snapshots idle runner resources without reserving a control-plane run.
func (s *Service) ProbeManifestDigest(ctx context.Context) (string, error) {
	if s == nil {
		return "", errors.New("runner service is required")
	}
	if s.snapshotGate.TryAcquire(1) {
		defer s.unlockSnapshot()
		manifest, err := s.probeManifestLocked(ctx, "", "")
		if err != nil {
			return "", err
		}
		return manifest.Digest, nil
	}
	s.mu.Lock()
	cachedDigest := s.lastManifestDigest
	s.mu.Unlock()
	if cachedDigest != "" {
		return cachedDigest, nil
	}
	if err := s.lockSnapshot(ctx); err != nil {
		return "", err
	}
	defer s.unlockSnapshot()
	manifest, err := s.probeManifestLocked(ctx, "", "")
	if err != nil {
		return "", err
	}
	return manifest.Digest, nil
}

// ProbeManifest snapshots runner resources for command and capability discovery without reserving a control-plane run.
func (s *Service) ProbeManifest(ctx context.Context, environmentProfile string) (runnerpayload.Manifest, error) {
	return s.ProbeManifestForCWD(ctx, "", environmentProfile)
}

// ProbeManifestForCWD discovers resources in a validated runner-host directory.
func (s *Service) ProbeManifestForCWD(ctx context.Context, cwd, environmentProfile string) (runnerpayload.Manifest, error) {
	return s.ProbeManifestForCWDWithOptions(ctx, cwd, environmentProfile, nil)
}

// ProbeManifestForCWDWithOptions scopes discovery restrictions to this request.
func (s *Service) ProbeManifestForCWDWithOptions(ctx context.Context, cwd, environmentProfile string, options *llmtypes.ExecutionOptions) (runnerpayload.Manifest, error) {
	return s.ProbeManifestForProfile(ctx, cwd, "", environmentProfile, options)
}

// ProbeManifestForProfile selects the same embedded environment preferences as
// run.open. Standalone loaders ignore modelProfile and retain runner ownership.
func (s *Service) ProbeManifestForProfile(ctx context.Context, cwd, modelProfile, environmentProfile string, options *llmtypes.ExecutionOptions) (runnerpayload.Manifest, error) {
	if s == nil {
		return runnerpayload.Manifest{}, errors.New("runner service is required")
	}
	if err := (protocol.WorkspaceDiscoverParams{Options: options}).Validate(); err != nil {
		return runnerpayload.Manifest{}, err
	}
	if err := s.lockSnapshot(ctx); err != nil {
		return runnerpayload.Manifest{}, err
	}
	defer s.unlockSnapshot()
	return s.probeManifestWithOptionsLocked(ctx, cwd, modelProfile, environmentProfile, options)
}

func (s *Service) probeManifestLocked(ctx context.Context, cwd, environmentProfile string) (runnerpayload.Manifest, error) {
	return s.probeManifestWithOptionsLocked(ctx, cwd, "", environmentProfile, nil)
}

func (s *Service) probeManifestWithOptionsLocked(ctx context.Context, cwd, modelProfile, environmentProfile string, options *llmtypes.ExecutionOptions) (runnerpayload.Manifest, error) {
	var wire runnerpayload.Manifest
	err := s.probeEnvironmentLocked(ctx, cwd, modelProfile, environmentProfile, options, false, func(probe environmentProbe) error {
		var err error
		wire, err = buildWireManifest(probe.manifest, probe.config, probe.runtime, probe.runnerID, "runner-manifest-probe", probe.generation, nil)
		return err
	})
	if err != nil {
		return runnerpayload.Manifest{}, err
	}
	if options == nil && cwd == "" && modelProfile == "" && normalizeEnvironmentProfile(environmentProfile) == "" {
		s.mu.Lock()
		s.lastManifestDigest = wire.Digest
		s.mu.Unlock()
	}
	return wire, nil
}

// environmentProbe is a workspace environment opened as a run would open it,
// without starting a model turn.
type environmentProbe struct {
	manifest   agentenv.Manifest
	config     llmtypes.Config
	runtime    *extensions.Runtime
	runnerID   string
	generation int64
}

// probeEnvironmentLocked opens the workspace environment for inspection and
// releases every probe resource after inspect returns. listBackgroundTools lets
// extensions register background-only tools while refusing background work.
func (s *Service) probeEnvironmentLocked(ctx context.Context, cwd, modelProfile, environmentProfile string, options *llmtypes.ExecutionOptions, listBackgroundTools bool, inspect func(environmentProbe) error) (probeErr error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("runner service is closed")
	}
	runnerID := s.runnerID
	generation := s.generation
	codeExecution := s.codeExecution
	s.mu.Unlock()
	resolvedCWD, err := s.instanceProvider.ResolveWorkingDirectory(ctx, cwd)
	if err != nil {
		return errors.Wrap(err, "failed to resolve runner manifest probe working directory")
	}
	resolvedCWD = strings.TrimSpace(resolvedCWD)
	if resolvedCWD == "" {
		return errors.New("runner manifest probe instance provider resolved an empty working directory")
	}
	instance, err := s.instanceProvider.Create(ctx, ExecutionInstanceSpec{
		RunID:          "runner-manifest-probe",
		ConversationID: "runner-manifest-probe",
		CWD:            resolvedCWD,
		Probe:          true,
	})
	if err != nil {
		return errors.Wrap(err, "failed to create runner manifest probe instance")
	}
	if instance == nil {
		return errors.New("runner manifest probe instance provider returned nil")
	}
	workingDirectory := strings.TrimSpace(instance.WorkingDirectory())
	if workingDirectory == "" {
		return s.closeProbeResources(ctx, nil, instance, errors.New("runner manifest probe instance returned an empty working directory"))
	}
	if workingDirectory != resolvedCWD {
		return s.closeProbeResources(ctx, nil, instance, errors.Errorf("runner manifest probe instance returned working directory %q, expected %q", workingDirectory, resolvedCWD))
	}

	config, err := s.loadConfig(workingDirectory, modelProfile, environmentProfile)
	if err != nil {
		return s.closeProbeResources(ctx, nil, instance, errors.Wrap(err, "failed to load runner configuration"))
	}
	config, err = llmtypes.ApplyEnvironmentOptions(config, options)
	if err != nil {
		return s.closeProbeResources(ctx, nil, instance, errors.Wrap(err, "failed to apply runner discovery options"))
	}
	config.WorkingDirectory = workingDirectory
	settleCodeMode(&config)
	if !codeExecution {
		if config.CodeMode == "only" {
			return s.closeProbeResources(ctx, nil, instance, errors.New("code_mode only requires code execution support from the daemon; upgrade the daemon or use code_mode on/off"))
		}
		config.CodeMode = ""
	}
	extensionConfig, err := extensions.LoadConfigFromSettings(config.ExtensionSettings)
	if err != nil {
		return s.closeProbeResources(ctx, nil, instance, errors.Wrap(err, "failed to load runner extension configuration"))
	}
	probeCtx := s.decorateRunContext(ctx, "runner-manifest-probe", "runner-manifest-probe")
	capabilities := extensions.RuntimeCapabilitiesFromContext(probeCtx)
	capabilities.BackgroundTasks = false
	probeCtx = extensions.ContextWithRuntimeCapabilities(probeCtx, capabilities)
	probeCtx, cancelProbe := context.WithCancel(probeCtx)
	defer cancelProbe()
	runtime, release, err := s.inspectionRuntime(probeCtx, workingDirectory, environmentProfile, config, extensionConfig, listBackgroundTools)
	if release != nil {
		defer func() {
			probeErr = combineCleanupErrors(probeErr, runBoundedCleanup(context.WithoutCancel(probeCtx), s.cleanupTimeout, "runner discovery runtime", func(context.Context) error { return release() }))
		}()
	}
	if err != nil {
		return s.closeProbeResources(probeCtx, nil, instance, errors.Wrap(err, "failed to initialize runner extensions"))
	}
	config.Extensions = runtime
	environment := s.environmentFactory(workingDirectory, runtime)
	if environment == nil {
		return s.closeProbeResources(probeCtx, nil, instance, errors.New("runner environment factory returned nil"))
	}
	manifest, err := environment.Open(probeCtx, agentenv.RunSpec{
		ConversationID: "runner-manifest-probe",
		Config:         config,
		InvokedBy:      "runner.manifest",
	})
	if err != nil {
		return s.closeProbeResources(probeCtx, environment, instance, errors.Wrap(err, "failed to probe runner environment"))
	}
	if err := inspect(environmentProbe{manifest: manifest, config: config, runtime: runtime, runnerID: runnerID, generation: generation}); err != nil {
		return s.closeProbeResources(probeCtx, environment, instance, err)
	}
	return s.closeProbeResources(probeCtx, environment, instance, nil)
}

// HeartbeatSnapshot returns the legacy singular-run heartbeat shape.
func (s *Service) HeartbeatSnapshot() (protocol.RunnerState, string, string) {
	state, runIDs, digest := s.HeartbeatSnapshotRuns()
	if len(runIDs) == 1 {
		return state, runIDs[0], digest
	}
	return state, "", digest
}

// HeartbeatSnapshotRuns returns current application health and all active run IDs.
func (s *Service) HeartbeatSnapshotRuns() (protocol.RunnerState, []string, string) {
	if s == nil {
		return protocol.RunnerStateError, nil, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runs) == 0 {
		return protocol.RunnerStateIdle, nil, s.lastManifestDigest
	}
	state := protocol.RunnerStateStopping
	for _, run := range s.runs {
		if !run.stopping && !run.closing {
			state = protocol.RunnerStateRunning
			break
		}
	}
	return state, activeRunIDs(s.runs), s.lastManifestDigest
}

func activeRunIDs(runs map[string]*activeRun) []string {
	result := make([]string, 0, len(runs))
	for runID := range runs {
		result = append(result, runID)
	}
	sort.Strings(result)
	return result
}

func (s *Service) executeCommand(ctx context.Context, params runnerpayload.CommandExecuteParams) (runnerpayload.CommandExecuteResult, error) {
	run, operationCtx, finish, err := s.beginRunOperation(ctx, params.RunID, params.EnvironmentRevision, false)
	if err != nil {
		return runnerpayload.CommandExecuteResult{}, err
	}
	defer finish()
	s.mu.Lock()
	runConfig := run.config
	invokedBy := run.invokedBy
	s.mu.Unlock()
	result, err := run.environment.ExecuteCommand(operationCtx, agentenv.CommandRequest{
		Message: params.Message,
		RunSpec: agentenv.RunSpec{
			ConversationID: run.conversationID,
			Config:         runConfig,
			InvokedBy:      invokedBy,
		},
	})
	if err != nil {
		return runnerpayload.CommandExecuteResult{}, err
	}
	if applier, ok := run.environment.(interface{ ApplyCommandResult(agentenv.CommandResult) }); ok {
		applier.ApplyCommandResult(result)
	}
	s.mu.Lock()
	result.ApplyToConfig(&run.config)
	s.mu.Unlock()
	return runnerpayload.CommandExecuteResult{
		Matched:         result.Matched,
		Action:          string(result.Action),
		CommandName:     result.CommandName,
		Response:        result.Response,
		Prompt:          result.Prompt,
		Display:         result.Display,
		DisplayOverride: result.DisplayOverride,
		RecipeName:      result.RecipeName,
		AllowedTools:    append([]string(nil), result.AllowedTools...),
	}, nil
}

func (s *Service) dispatchLifecycle(ctx context.Context, params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
	run, operationCtx, finish, err := s.beginRunOperation(ctx, params.RunID, params.EnvironmentRevision, false)
	if err != nil {
		return runnerpayload.LifecycleDispatchResult{}, err
	}
	defer finish()
	if params.Strict {
		operationCtx = extensions.ContextWithStrictToolPolicy(operationCtx)
	}

	switch params.Event {
	case runnerpayload.LifecycleUserMessage:
		message, err := run.environment.ProcessUserMessage(operationCtx, params.Message)
		return runnerpayload.LifecycleDispatchResult{Message: message}, err
	case runnerpayload.LifecycleAgentStart:
		s.mu.Lock()
		run.agentStarted = true
		s.mu.Unlock()
		return runnerpayload.LifecycleDispatchResult{}, run.environment.DispatchAgentStart(operationCtx)
	case runnerpayload.LifecycleTurnStart:
		return runnerpayload.LifecycleDispatchResult{}, run.environment.DispatchTurnStart(operationCtx, params.TurnNumber)
	case runnerpayload.LifecycleAgentInit:
		decision, err := run.environment.ProcessAgentInit(operationCtx, params.SystemPrompt, params.AllowedTools)
		if err == nil {
			s.mu.Lock()
			run.turnTools = decision.TurnTools()
			s.mu.Unlock()
		}
		return runnerpayload.LifecycleDispatchResult{
			SystemPrompt:  decision.SystemPrompt,
			AllowedTools:  slices.Clone(decision.AllowedTools),
			ToolsModified: decision.ToolsModified,
		}, err
	case runnerpayload.LifecycleTurnEnd:
		messages, err := run.environment.DispatchTurnEnd(operationCtx, params.FinalOutput, params.TurnCount)
		return followUpLifecycleResult(messages), err
	case runnerpayload.LifecycleAgentEnd:
		messages, err := run.environment.DispatchAgentEnd(operationCtx, params.Messages)
		return followUpLifecycleResult(messages), err
	case runnerpayload.LifecycleToolCall:
		decision, err := run.environment.DispatchToolCall(operationCtx, agentenv.ToolRequest{
			Name:       params.ToolName,
			Input:      string(params.ToolInput),
			ToolCallID: params.ToolCallID,
		})
		input, encodeErr := rawJSON(decision.Input)
		if err == nil {
			err = encodeErr
		}
		return runnerpayload.LifecycleDispatchResult{
			Blocked:   decision.Blocked,
			Reason:    decision.Reason,
			ToolInput: input,
		}, err
	case runnerpayload.LifecycleToolUpdate, runnerpayload.LifecycleToolResult:
		if params.StructuredResult == nil {
			return runnerpayload.LifecycleDispatchResult{}, errors.New("structuredResult is required for tool output lifecycle")
		}
		request := agentenv.ToolOutputRequest{
			Name:             params.ToolName,
			Input:            string(params.ToolInput),
			ToolCallID:       params.ToolCallID,
			StructuredResult: *params.StructuredResult,
		}
		var decision agentenv.ToolOutputDecision
		if params.Event == runnerpayload.LifecycleToolUpdate {
			decision, err = run.environment.DispatchToolUpdate(operationCtx, request)
		} else {
			decision, err = run.environment.DispatchToolResult(operationCtx, request)
		}
		structured := decision.StructuredResult
		return runnerpayload.LifecycleDispatchResult{
			StructuredResult: &structured,
			Modified:         decision.Modified,
			Accepted:         decision.Accepted,
		}, err
	default:
		return runnerpayload.LifecycleDispatchResult{}, errors.Errorf("unsupported lifecycle event %q", params.Event)
	}
}

func followUpLifecycleResult(messages []extensions.FollowUpMessage) runnerpayload.LifecycleDispatchResult {
	result := runnerpayload.LifecycleDispatchResult{FollowUps: messages}
	for _, message := range messages {
		if message.Visibility == "" || message.Visibility == "visible" {
			result.FollowUpMessages = append(result.FollowUpMessages, message.Text)
		}
	}
	return result
}

func (s *Service) executeTool(ctx context.Context, params runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error) {
	if strings.TrimSpace(params.ToolCallID) == "" || strings.TrimSpace(params.Name) == "" {
		return runnerpayload.ToolExecuteResult{}, errors.New("toolCallId and name are required")
	}
	run, operationCtx, finish, err := s.beginRunOperation(ctx, params.RunID, params.EnvironmentRevision, false)
	if err != nil {
		return runnerpayload.ToolExecuteResult{}, err
	}
	defer finish()
	if params.Script {
		return s.executeScriptTool(operationCtx, run, params)
	}
	return s.executeRunTool(operationCtx, run, params, false, nil)
}

func (s *Service) runToolAllowed(run *activeRun, name string) bool {
	return s.runToolDenial(run, name) == ""
}

func (s *Service) runToolDenial(run *activeRun, name string) tooltypes.ToolOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	return run.turnTools.Denial(run.config, name)
}

// executeRunTool is shared by top-level RPCs and runner-local children.
// Callers own run-operation accounting and the invocation's cancellation context.
func (s *Service) executeRunTool(
	operationCtx context.Context,
	run *activeRun,
	params runnerpayload.ToolExecuteParams,
	nested bool,
	childUpdates agentenv.ToolUpdateSink,
) (result runnerpayload.ToolExecuteResult, err error) {
	started := time.Now()
	defer func() {
		outcome := "success"
		switch {
		case errors.Is(err, context.DeadlineExceeded),
			errors.Is(operationCtx.Err(), context.DeadlineExceeded),
			result.FailureKind == "timeout":
			outcome = "timeout"
		case errors.Is(err, context.Canceled),
			errors.Is(operationCtx.Err(), context.Canceled),
			result.FailureKind == "cancelled":
			outcome = "cancelled"
		case result.FailureKind == "blocked":
			outcome = "blocked"
		case err != nil, result.FailureKind != "",
			!result.Result.Structured.Success, result.Result.Error != "":
			outcome = "error"
		}
		result.Metrics = &runnerpayload.ToolExecutionMetrics{
			DurationNS: time.Since(started).Nanoseconds(),
			Outcome:    outcome,
		}
	}()

	if denial := s.runToolDenial(run, params.Name); denial != "" {
		blocked := agentenv.BlockedTurnTool(params.Name, string(params.Input), denial)
		return runnerpayload.ToolExecuteResult{
			Input:          params.Input,
			Result:         serializeToolResult(blocked.Result, blocked.StructuredResult, false),
			FailureKind:    blocked.FailureKind,
			FailureOutcome: blocked.FailureOutcome,
		}, nil
	}
	peer := s.currentPeer()
	if nested || params.Name == "code_execute" {
		operationCtx = extensions.ContextWithStrictToolPolicy(operationCtx)
	}
	if params.Name == "code_execute" {
		authority, err := s.codeExecutionContext(operationCtx, run, params)
		if err != nil {
			return runnerpayload.ToolExecuteResult{}, err
		}
		operationCtx = tools.ContextWithCodeExecution(operationCtx, authority)
	}
	operationCtx = contextWithRunnerModelHelper(operationCtx, peer, run.id, params.ToolCallID)
	operationCtx = contextWithRunnerArtifactResolver(operationCtx, peer, run.id, params.ToolCallID)
	operationCtx = contextWithRunnerProjectCaller(operationCtx, peer, run, params.ToolCallID)
	s.mu.Lock()
	runConfig := run.config.Clone()
	s.mu.Unlock()
	toolContext := tools.ToolContextFromThreadState(runConfig, run.conversationID, run.manifest.WorkingDirectory, nil)
	if peer != nil {
		toolContext.MetadataStore = &controlPlaneConversationForker{peer: peer, runID: run.id, toolCallID: params.ToolCallID, hierarchy: extensions.RuntimeCapabilitiesFromContext(operationCtx).ConversationHierarchy}
	}
	operationCtx = tools.ContextWithToolContext(operationCtx, toolContext)
	if run.browserEnabled && s.browserManager != nil && s.browserManager.Enabled() {
		operationCtx = extensions.ContextWithBrowserAcquirer(operationCtx, func(ctx context.Context) (browser.Connection, func(), error) {
			return s.browserManager.Acquire(ctx, browser.Scope{
				ConversationID: run.conversationID,
				CWD:            run.manifest.WorkingDirectory,
			})
		})
	}
	updateSink := childUpdates
	if !nested && params.WantUpdates {
		updateSink, err = toolUpdateSink(operationCtx, peer, run, params)
		if err != nil {
			return runnerpayload.ToolExecuteResult{}, err
		}
	}
	execution, err := run.environment.ExecuteTool(operationCtx, agentenv.ToolRequest{
		Name:       params.Name,
		Input:      string(params.Input),
		ToolCallID: params.ToolCallID,
	}, updateSink)
	if err != nil {
		return runnerpayload.ToolExecuteResult{}, err
	}
	input, err := rawJSON(execution.Input)
	if err != nil {
		return runnerpayload.ToolExecuteResult{}, err
	}
	var wire runnerpayload.ToolResult
	if nested {
		// Local children do not need provider/display formatting or transport truncation.
		// Never consult the original result after a policy hook replaced it.
		wire.Structured = execution.StructuredResult
		if !execution.Modified && wire.Structured.Metadata == nil && execution.Result != nil {
			wire.DisplayOutput = execution.Result.GetResult()
		}
	} else {
		wire = serializeToolResult(execution.Result, execution.StructuredResult, execution.Modified)
	}
	s.ingestAttachments(operationCtx, peer, run, params.ToolCallID, &wire, nested)
	return runnerpayload.ToolExecuteResult{
		Input:          input,
		Result:         wire,
		Modified:       execution.Modified,
		FailureKind:    execution.FailureKind,
		FailureOutcome: execution.FailureOutcome,
	}, nil
}

// toolUpdateSink sends transient output to the daemon under its own request.
func toolUpdateSink(ctx context.Context, peer Peer, run *activeRun, params runnerpayload.ToolExecuteParams) (agentenv.ToolUpdateSink, error) {
	requestID := protocol.RequestIDFromContext(ctx)
	if requestID == "" {
		return nil, errors.New("tool.execute request id is unavailable")
	}
	return func(update agentenv.ToolUpdate) {
		if peer == nil || update.Result == nil {
			return
		}
		var wire runnerpayload.ToolResult
		if params.Script {
			// The daemon shows a script's calls from the structured result alone.
			wire.Structured = update.StructuredResult
			wire.Structured.Data = nil
		} else {
			wire = serializeToolResult(update.Result, update.StructuredResult, update.Modified)
		}
		// Inline attachments are final-result ingress only. Updates have no
		// upload lifecycle and must not carry image bytes over the RPC link.
		wire.Structured.Attachments = slices.DeleteFunc(slices.Clone(wire.Structured.Attachments), func(attachment tooltypes.ToolAttachment) bool {
			return attachment.Data != ""
		})
		message := runnerpayload.ToolUpdateParams{
			RunID:      run.id,
			RequestID:  requestID,
			ToolCallID: params.ToolCallID,
			Sequence:   run.updates.Add(1),
			Result:     wire,
			Modified:   update.Modified,
		}
		if params.Script && json.Valid([]byte(update.Input)) {
			message.Input = json.RawMessage(update.Input)
		}
		_ = peer.NotifyUpdate(protocol.MethodToolUpdate, message)
	}, nil
}

type controlPlaneConversationForker struct {
	peer       Peer
	runID      string
	toolCallID string
	hierarchy  bool
}

func (*controlPlaneConversationForker) GetMetadata() map[string]any { return nil }

func (*controlPlaneConversationForker) SetMetadataValue(string, any) {}

func (f *controlPlaneConversationForker) ForkConversation(ctx context.Context) (string, error) {
	if f == nil || f.peer == nil {
		return "", llmtypes.ErrConversationForkUnavailable
	}
	asChild := convtypes.ConversationForkAsChildFromContext(ctx)
	if asChild && !f.hierarchy {
		return "", errors.Wrap(llmtypes.ErrConversationForkUnavailable, "daemon does not support conversation hierarchy")
	}
	params := runnerpayload.ConversationForkParams{
		RunID:      f.runID,
		ToolCallID: f.toolCallID,
		Name:       conversationmeta.ConversationForkNameFromContext(ctx),
		AsChild:    asChild,
	}
	var result runnerpayload.ConversationForkResult
	if err := f.peer.Call(ctx, protocol.MethodConversationFork, params, &result); err != nil {
		var rpcErr *protocol.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrorCodeUnavailable {
			return "", llmtypes.ErrConversationForkUnavailable
		}
		return "", err
	}
	result.ConversationID = strings.TrimSpace(result.ConversationID)
	if result.ConversationID == "" {
		return "", errors.New("server returned an empty conversation fork ID")
	}
	return result.ConversationID, nil
}

// settleCodeMode resolves a run's code mode once, before its manifest is built:
// an explicit codeMode option or an allowlist that excludes code_execute applies
// here. The settled mode travels in the manifest config, so the consumed option is
// cleared to keep a single source of truth on both sides of the runner link.
func settleCodeMode(config *llmtypes.Config) {
	config.CodeMode = config.EffectiveCodeMode()
	if config.ExecutionOptions != nil {
		config.ExecutionOptions.CodeMode = nil
	}
}

func serializeToolResult(result tooltypes.ToolResult, structured tooltypes.StructuredToolResult, modified bool) runnerpayload.ToolResult {
	// Machine data is runner-local input for code-mode children, which never use
	// this function. Nothing beyond the runner reads it, so never send it over
	// the link, where it could exceed the frame limit or enter history.
	structured.Data = nil
	// Rebuild code-mode output from the effective, media-pruned snapshot, never
	// the pre-hook ToolResult. This preserves images a hook chose to keep.
	var code tooltypes.CodeExecutionMetadata
	if structured.ToolName == "code_execute" && tooltypes.ExtractMetadata(structured.Metadata, &code) {
		result = tools.CodeExecuteResult{
			Metadata:    code,
			Error:       structured.Error,
			Attachments: structured.Attachments,
		}
		modified = false
	}
	if modified {
		// Result hooks can redact a parent or a streamed snapshot, too. Never
		// serialize the pre-hook body alongside the effective structured result.
		output := renderers.NewRendererRegistry().Render(structured)
		return runnerpayload.ToolResult{
			AssistantFacing: output,
			DisplayOutput:   output,
			Error:           structured.Error,
			Structured:      structured,
		}
	}
	if result == nil {
		result = tooltypes.BaseToolResult{Error: "runner environment returned no tool result"}
	}
	if structured.ToolName == "" {
		structured = result.StructuredData()
		structured.Data = nil
	}
	errorMessage := result.GetError()
	if errorMessage == "" {
		errorMessage = structured.Error
	}
	wire := runnerpayload.ToolResult{
		AssistantFacing: result.AssistantFacing(),
		DisplayOutput:   serializeToolDisplayOutput(result, structured.ToolName),
		Error:           errorMessage,
		Structured:      structured,
	}
	if multimodal, ok := result.(tooltypes.MultiModalToolResult); ok {
		wire.ContentParts = append([]tooltypes.ToolResultContentPart(nil), multimodal.ContentParts()...)
	}
	return wire
}

func serializeToolDisplayOutput(result tooltypes.ToolResult, toolName string) string {
	// Bash can spill arbitrarily large output to disk. Its structured metadata
	// already carries the bounded display snapshot, so avoid reading the full file.
	if toolName == "bash" {
		return ""
	}
	output := result.GetResult()
	if len(output) <= maxToolDisplayOutputBytes {
		return output
	}
	limit := maxToolDisplayOutputBytes - len(toolDisplayOutputTruncationMarker)
	for limit > 0 && !utf8.RuneStart(output[limit]) {
		limit--
	}
	return output[:limit] + toolDisplayOutputTruncationMarker
}

func (s *Service) beginRunOperation(ctx context.Context, runID string, revision int64, nested bool) (*activeRun, context.Context, func(), error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, nil, nil, ctx.Err()
	}
	s.mu.Lock()
	run, err := s.activeRunLocked(runID)
	if err != nil {
		s.mu.Unlock()
		return nil, nil, nil, err
	}
	if run.opening || run.closing || run.stopping || run.ctx.Err() != nil || run.environment == nil {
		s.mu.Unlock()
		return nil, nil, nil, errors.New("runner environment is not ready")
	}
	if run.manifest.EnvironmentRevision != revision {
		s.mu.Unlock()
		return nil, nil, nil, errors.New("runner environment revision is stale")
	}
	// Already-admitted code parents own their children until they settle. Blocking
	// those children behind a reload would deadlock the drain.
	if run.reloading && !nested {
		s.mu.Unlock()
		return nil, nil, nil, errors.New("runner environment is reloading")
	}
	run.ops.Add(1)
	run.environmentOps.Add(1)
	s.mu.Unlock()

	operationCtx, cancel := runOperationContext(ctx, run)
	operationCtx = s.decorateRunContext(operationCtx, run.id, run.conversationID)
	finish := func() {
		cancel()
		run.environmentOps.Done()
		run.ops.Done()
	}
	return run, operationCtx, finish, nil
}

func runOperationContext(ctx context.Context, run *activeRun) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Keep request values, including its RPC span. The run contributes only an
	// additional cancellation signal, not its long-lived trace parent.
	operationCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(run.ctx, cancel)
	return operationCtx, func() {
		stop()
		cancel()
	}
}

func (s *Service) decorateRunContext(ctx context.Context, runID, conversationID string) context.Context {
	ctx = s.decorateRunLogContext(ctx, runID, conversationID)
	s.mu.Lock()
	remoteProfiles := s.remoteProfiles
	conversationHierarchy := s.conversationHierarchy
	runnerID := s.runnerID
	s.mu.Unlock()
	ctx = extensions.ContextWithRunnerID(ctx, runnerID)
	ctx = extensions.ContextWithRuntimeCapabilities(ctx, extensions.RuntimeCapabilities{
		BackgroundTasks:       true,
		Browser:               s.browserManager != nil && s.browserManager.Enabled(),
		RemoteProfiles:        remoteProfiles,
		ConversationHierarchy: conversationHierarchy,
	})
	ctx = extensions.ContextWithBackgroundTaskHost(ctx, s)
	ctx = extensions.ContextWithUIInputBroker(ctx, s)
	ctx = extensions.ContextWithExtensionUIHost(ctx, s)
	ctx = extensions.ContextWithExtensionUIScope(ctx, conversationID)
	return context.WithValue(ctx, runnerRunIDContextKey{}, strings.TrimSpace(runID))
}

func (s *Service) decorateRunLogContext(ctx context.Context, runID, conversationID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil {
		return ctx
	}
	s.mu.Lock()
	runnerID := s.runnerID
	generation := s.generation
	workspace := s.workspace
	s.mu.Unlock()
	log := logger.G(ctx).WithFields(map[string]any{
		"workspace":       workspace,
		"run_id":          strings.TrimSpace(runID),
		"conversation_id": strings.TrimSpace(conversationID),
	})
	if runnerID = strings.TrimSpace(runnerID); runnerID != "" {
		log = log.WithField("runner_id", runnerID)
	}
	if generation > 0 {
		log = log.WithField("generation", generation)
	}
	if requestID := protocol.RequestIDFromContext(ctx); requestID != "" {
		log = log.WithField("request_id", requestID)
	}
	return logger.WithLogger(ctx, log)
}

func (s *Service) activeRunLocked(runID string) (*activeRun, error) {
	if len(s.runs) == 0 {
		return nil, errNoActiveRun
	}
	runID = strings.TrimSpace(runID)
	run := s.runs[runID]
	if runID == "" || run == nil {
		return nil, errors.Wrap(errNoActiveRun, "request belongs to another runner run")
	}
	return run, nil
}

func (s *Service) currentPeer() Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peer
}

func (s *Service) reportEnvironmentError(ctx context.Context, runID string, err error) {
	if err == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	peer := s.peer
	run := s.runs[strings.TrimSpace(runID)]
	s.mu.Unlock()
	if run == nil {
		return
	}
	logCtx := s.decorateRunLogContext(ctx, run.id, run.conversationID)
	logger.G(logCtx).WithError(err).Error("runner environment error")
	if peer != nil {
		notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(logCtx), 10*time.Second)
		defer cancel()
		if notifyErr := peer.Notify(notifyCtx, protocol.MethodRunEnvironmentError, protocol.EnvironmentErrorParams{RunID: run.id, Message: err.Error()}); notifyErr != nil {
			logger.G(logCtx).WithError(notifyErr).Warn("failed to report runner environment error to server")
		}
	}
}

// AbortActiveRun releases all local run resources after a connection loss.
func (s *Service) AbortActiveRun(ctx context.Context) error {
	if s == nil {
		return nil
	}
	activeErr := s.abortActiveRuns(ctx, true)
	// A lost connection also invalidates retained workers' connection-scoped
	// authority, even when their foreground run already completed.
	return combineCleanupErrors(activeErr, s.closeAllBackgroundResources(ctx))
}

func (s *Service) abortActiveRuns(ctx context.Context, detachPeer bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if detachPeer {
		s.peer = nil
		for relay := range s.browserRelays {
			relay.cancel()
		}
	}
	if len(s.runs) == 0 {
		s.mu.Unlock()
		return nil
	}
	runs := make([]*activeRun, 0, len(s.runs))
	for _, run := range s.runs {
		runs = append(runs, run)
	}
	s.mu.Unlock()

	errorsByRun := make(chan error, len(runs))
	var cleanup sync.WaitGroup
	cleanup.Add(len(runs))
	for _, run := range runs {
		go func() {
			defer cleanup.Done()
			outcome := llmtypes.NewAgentRunOutcome(context.Canceled, "")
			if err := s.closeActiveRun(ctx, run, &outcome); err != nil {
				errorsByRun <- err
			}
		}()
	}
	cleanup.Wait()
	close(errorsByRun)
	var firstErr error
	for err := range errorsByRun {
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) lockSnapshot(ctx context.Context) error {
	if s == nil || s.snapshotGate == nil {
		return errors.New("runner snapshot gate is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx := ctx
	cancel := func() {}
	if s.snapshotWaitTimeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, s.snapshotWaitTimeout)
	}
	defer cancel()
	if err := s.snapshotGate.Acquire(waitCtx, 1); err != nil {
		return errors.Wrap(err, "failed to wait for runner environment snapshot")
	}
	return nil
}

func (s *Service) unlockSnapshot() {
	if s != nil && s.snapshotGate != nil {
		s.snapshotGate.Release(1)
	}
}

// Close releases an active environment and any runtime manager owned by the service.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.workspaceSessionsStop != nil {
			close(s.workspaceSessionsStop)
		}
		clear(s.workspaceSessionLeases)
		terminals := make([]*workspaceTerminalManager, 0, len(s.terminalManagers))
		for _, manager := range s.terminalManagers {
			terminals = append(terminals, manager)
		}
		s.mu.Unlock()
		s.closeBrowserRelays()
		cleanupCtx := context.Background()
		if s.ctx != nil {
			cleanupCtx = context.WithoutCancel(s.ctx)
		}
		// Graceful shutdown keeps reverse RPC available while extensions release
		// UI routing; connection-loss aborts detach the dead peer.
		activeErr := s.abortActiveRuns(cleanupCtx, false)
		if s.browserManager != nil {
			activeErr = combineCleanupErrors(activeErr, s.browserManager.Close())
		}
		activeErr = combineCleanupErrors(activeErr, s.closeAllBackgroundResources(cleanupCtx))
		if s.ownedRuntime != nil {
			activeErr = combineCleanupErrors(activeErr, runBoundedCleanup(cleanupCtx, s.cleanupTimeout, "runner runtime manager", func(context.Context) error {
				return s.ownedRuntime.Close()
			}))
		}
		terminalErrors := make(chan error, len(terminals))
		for _, manager := range terminals {
			go func() { terminalErrors <- manager.Close() }()
		}
		for range terminals {
			activeErr = combineCleanupErrors(activeErr, <-terminalErrors)
		}
		s.mu.Lock()
		s.closeErr = activeErr
		s.mu.Unlock()
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeErr
}

func waitForRunOperations(ctx context.Context, timeout time.Duration, run *activeRun) error {
	if run == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		run.ops.Wait()
		close(done)
	}()
	waitCtx, cancel := cleanupContext(ctx, timeout)
	defer cancel()
	select {
	case <-done:
		return nil
	case <-waitCtx.Done():
		return errors.Wrap(waitCtx.Err(), "timed out waiting for runner operations to stop")
	}
}

func closeExecutionResources(ctx context.Context, timeout time.Duration, environment agentenv.Environment, instance ExecutionInstance) error {
	var firstErr error
	if environment != nil {
		firstErr = runBoundedCleanup(ctx, timeout, "runner environment", environment.Close)
	}
	if instance != nil {
		if err := runBoundedCleanup(ctx, timeout, "runner execution instance", instance.Close); firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func runBoundedCleanup(ctx context.Context, timeout time.Duration, resource string, closeFunc func(context.Context) error) error {
	cleanupCtx, cancel := cleanupContext(ctx, timeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- closeFunc(cleanupCtx)
	}()
	select {
	case err := <-done:
		return err
	case <-cleanupCtx.Done():
		return errors.Wrapf(cleanupCtx.Err(), "timed out closing %s", resource)
	}
}

func cleanupContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = defaultCleanupTimeout
	}
	return context.WithTimeout(context.WithoutCancel(ctx), timeout)
}

func combineCleanupErrors(waitErr, closeErr error) error {
	switch {
	case waitErr == nil:
		return closeErr
	case closeErr == nil:
		return waitErr
	default:
		return errors.Wrapf(waitErr, "resource cleanup also failed: %v", closeErr)
	}
}

func rawJSON(value string) (json.RawMessage, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "{}"
	}
	if !json.Valid([]byte(value)) {
		return nil, errors.New("runner tool input is not valid JSON")
	}
	return json.RawMessage(value), nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func normalizeEnvironmentProfile(profile string) string {
	profile = strings.TrimSpace(profile)
	if strings.EqualFold(profile, "default") {
		return ""
	}
	return profile
}

func decodeParams[T any](params json.RawMessage) (T, *protocol.RPCError) {
	var value T
	if err := json.Unmarshal(params, &value); err != nil {
		return value, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: err.Error()}
	}
	return value, nil
}

func rpcResult(result any, err error) (any, *protocol.RPCError) {
	if err == nil {
		return result, nil
	}
	message := err.Error()
	code := protocol.ErrorCodeInternal
	switch {
	case errors.Is(err, errWorkspaceSessionDiscarded):
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeStale, Message: message, Data: protocol.RPCErrorData{Reason: protocol.ErrorReasonWorkspaceSessionDiscarded}}
	case errors.Is(err, errWorkspaceSessionClosed):
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeStale, Message: message, Data: protocol.RPCErrorData{Reason: protocol.ErrorReasonWorkspaceSessionClosed}}
	case errors.Is(err, errNoActiveRun):
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeStale, Message: message, Data: protocol.RPCErrorData{Reason: protocol.ErrorReasonRunNotActive}}
	case errors.Is(err, ErrInvalidWorkingDirectory):
		code = protocol.ErrorCodeInvalidParams
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code = protocol.ErrorCodeUnavailable
	case strings.Contains(message, "busy"), strings.Contains(message, "active run"):
		code = protocol.ErrorCodeBusy
	case strings.Contains(message, "another"), strings.Contains(message, "already"), strings.Contains(message, "is bound to working directory"):
		code = protocol.ErrorCodeConflict
	case strings.Contains(message, "required"), strings.Contains(message, "invalid"), strings.Contains(message, "unsupported"):
		code = protocol.ErrorCodeInvalidParams
	case strings.Contains(message, "not ready"), strings.Contains(message, "closed"), strings.Contains(message, "registration"):
		code = protocol.ErrorCodeUnavailable
	}
	return nil, &protocol.RPCError{Code: code, Message: message}
}

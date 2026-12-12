package tui

import (
	"context"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	chat "github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/messagehistory"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/yuin/goldmark"
)

// Config configures the native chat TUI.
type Config struct {
	ConversationID          string
	Profile                 string
	ProfileOptions          []string
	ProfileSettings         map[string]ProfileSettings
	Model                   string
	ModelOptions            []string
	EnvironmentProfile      string
	ReasoningEffort         string
	ReasoningEffortOptions  []string
	ReasoningEffortExplicit bool
	CWD                     string
	DefaultCWD              string
	Theme                   string
	WelcomeStyle            string
	WelcomeEffect           string
	ImageProtocol           string          // Inline image protocol setting; see termimage.ParseSetting.
	ServerURL               string          // Connected control-plane base URL for relative image links.
	Runner                  chat.ChatRunner // Required unless Initialize is set; the daemon owns execution.
	// Initialize optionally prepares the daemon connection after the TUI renders.
	// Until it succeeds, typing and quitting remain available but submission is disabled.
	Initialize func(context.Context) (Config, error)
	Remote     bool // Deprecated: exported Run always uses daemon-backed discovery and history.
}

// ProfileSettings contains control-plane-owned model and reasoning settings for one profile.
type ProfileSettings struct {
	Model                  string
	ModelOptions           []string
	ReasoningEffort        string
	ReasoningEffortOptions []string
	ModelReasoningEfforts  map[string][]string
}

type entryKind int

const (
	entryUser entryKind = iota
	entryAssistant
	entryInfo
)

type detailKind int

const (
	detailThoughts detailKind = iota
	detailTools
	detailCompaction
)

type thoughtBlock struct {
	text string
	done bool
}

type toolCall struct {
	id              string
	name            string
	input           string
	result          string
	startedAt       time.Time
	done            bool
	failed          bool
	structured      *tooltypes.StructuredToolResult
	expanded        bool
	expandedChanges map[int]bool
	expandedCode    map[string]bool
}

type assistantBlockKind int

const (
	blockText assistantBlockKind = iota
	blockThoughts
	blockTools
	blockCompaction
	blockResourcesReloaded
)

type markdownKind int

const (
	markdownAssistant markdownKind = iota
	markdownThought
)

type assistantBlock struct {
	kind             assistantBlockKind
	text             string
	thoughts         []thoughtBlock
	tools            []toolCall
	expanded         bool
	compaction       *llmtypes.CompactionMarker
	resourceReloadID string
	// resourceReloadRefused marks a reload that kept the previous environment.
	resourceReloadRefused bool
}

type chatEntry struct {
	extensionID string
	kind        entryKind
	title       string
	content     string
	blocks      []assistantBlock

	// Voice updates replace one utterance without sharing the coding reply.
	realtimeID     string
	realtimeAnchor int    // Server-owned coding-message position for this utterance.
	realtimeSeq    uint64 // Arrival order of a live caption; zero when loaded from history.
	codingSpan     *codingSpan
}

// codingSpan is the inclusive range of saved coding-message positions that one
// entry renders. Consecutive saved assistant messages share one entry, as live
// streaming does, so captions can still be positioned without splitting replies.
type codingSpan struct{ first, last int }

func extendCodingSpan(span *codingSpan, anchor *int) *codingSpan {
	if anchor == nil {
		return span
	}
	if span == nil {
		return &codingSpan{first: *anchor, last: *anchor}
	}
	return &codingSpan{first: min(span.first, *anchor), last: max(span.last, *anchor)}
}

type historySearchState struct {
	originalDraft string
	query         string
	matches       []string
	selected      int
}

type detailRegion struct {
	entryIndex  int
	blockIndex  int
	kind        detailKind
	line        int
	toolStart   int
	toolEnd     int
	changeIndex int
	codeKey     string
	expanded    bool
}

// conversationState contains the presentation and execution state owned by one
// conversation. The active state is embedded into model so existing rendering
// helpers can continue to access fields such as m.entries and m.status while
// background conversations remain independently addressable.
type conversationState struct {
	key                    string
	conversationID         string
	parentConversationID   string
	conversationWasResumed bool
	loaded                 bool
	title                  string
	updatedAt              time.Time
	unread                 bool

	profile                 string
	profileOptions          []string
	profileIndex            int
	selectedModel           string
	modelOptions            []string
	reasoningEffort         string
	reasoningEffortOptions  []string
	reasoningEffortIndex    int
	reasoningEffortExplicit bool

	reasoningPickerOpen  bool
	reasoningPickerIndex int
	modelPickerOpen      bool
	modelPickerIndex     int
	modelPickerQuery     string
	cwd                  string
	requestedCWD         string
	slashCommands        []slashcommands.Command
	slashCommandIndex    int
	slashCommandErr      error
	slashDismissedDraft  string
	extensionShortcuts   []extensions.Shortcut
	shortcutDigest       string
	extensionCount       *int
	resourcesLoading     bool
	resourceReload       bool
	discoveryID          uint64
	realtimeCaptionSeq   uint64 // Counts live captions received for this conversation.
	readinessStartedAt   time.Time
	readyDuration        time.Duration

	messageHistoryScopeCWD                        string
	initialHistoryPending                         bool
	deferSubmitUntilHistory                       bool
	submitAfterHistoryLoad                        string
	submitAfterHistoryLoadPreserveComposer        bool
	extensionDiscoveryBlocked                     bool
	extensionLifecyclePending                     bool
	submitAfterExtensionLifecycle                 string
	submitAfterExtensionLifecyclePreserveComposer bool
	messageHistory                                []string
	historySearch                                 *historySearchState

	draft          string
	pastePending   bool
	viewportOffset int
	autoFollow     bool

	entries                 []chatEntry
	activeAssistantEntry    int
	hasActiveAssistantEntry bool
	usage                   llmtypes.Usage

	running                bool
	runCancelling          bool
	activeRunID            int
	workingFrame           int
	cancelRun              context.CancelFunc
	streamRunID            int
	streamTurn             int
	cancelStream           context.CancelFunc
	streamReconnectAttempt int
	streamTurnUncertain    bool
	streamConnectedActive  bool

	queuedSteering    []string
	queuedFollowUps   []string
	steerError        string
	status            string
	err               error
	activeUIPrompt    *uiPromptState
	suspendedUIPrompt *uiPromptState
}

type conversationDefaults struct {
	profile                 string
	profileOptions          []string
	selectedModel           string
	modelOptions            []string
	reasoningEffort         string
	reasoningEffortOptions  []string
	reasoningEffortExplicit bool
	cwd                     string
	requestedCWD            string
	slashCommands           []slashcommands.Command
}

type conversationRun struct {
	conversationKey string
	streamedError   string
	turnID          string
	cancel          context.CancelFunc
	observed        bool
	cancelled       bool
}

type extensionShortcutCall struct {
	conversationKey string
	cancel          context.CancelFunc
}

type transcriptElapsedClock struct {
	markers []rune
	width   int
	render  func(time.Time) string
}

type model struct {
	*conversationState
	audio *tuiAudioSession

	initialize             func(context.Context) (Config, error)
	startupPending         bool
	startupErr             error
	startupStartedAt       time.Time
	closeInitializedRunner func()

	ctx                context.Context
	cancel             context.CancelFunc
	runner             chat.ChatRunner
	conversationSource chat.ConversationSource
	conversationStream chat.ConversationStreamer
	serverURL          string
	remote             bool
	remoteDefaultCWD   string
	environmentProfile string
	profileSettings    map[string]ProfileSettings
	extensionRuntimes  *extensions.RuntimeManager
	extensionUI        *tuiExtensionUIHost
	extensionWidgets   map[extensionUIKey]tuiExtensionWidget
	widgetOrder        []extensionUIKey
	expandedWidgets    map[extensionUIKey]bool
	widgetOffsets      map[extensionWidgetOffsetKey]int
	extensionSurfaces  map[extensionUIKey]tuiExtensionSurface
	// extensionSurfaceOrder is both the overlay z-order and the focus stack.
	extensionSurfaceOrder []extensionUIKey

	conversations                   map[string]*conversationState
	activeConversationKey           string
	nextConversationKey             int
	nextConversationListRequestID   int
	nextConversationSearchRequestID int
	conversationDefaults            conversationDefaults
	conversationPicker              *conversationPickerState

	theme          tuiTheme
	themeSelection string

	images *tuiImages

	messageHistoryStore *messagehistory.Store

	viewport    viewport.Model
	textarea    textarea.Model
	clipboard   func(context.Context) (clipboardContents, error)
	spinner     spinner.Model
	welcome     welcomeAnimation
	welcomeSpin welcomeSpinAnimation

	width  int
	height int

	pendingRefresh           bool
	pendingRefreshBottom     bool
	captureTranscriptElapsed bool
	transcriptElapsedClocks  []transcriptElapsedClock

	assistantMarkdownRenderer      goldmark.Markdown
	assistantMarkdownRendererWidth int
	thoughtMarkdownRenderer        goldmark.Markdown
	thoughtMarkdownRendererWidth   int

	quitAfterRun  bool
	nextRunID     int
	runs          map[int]*conversationRun
	runByState    map[string]int
	shortcutCalls map[int]*extensionShortcutCall
	runCh         chan tea.Msg

	terminalTitleEpoch time.Time

	detailRegions      []detailRegion
	shortcutsOpen      bool
	aboutDialog        *aboutDialogState
	nextAboutRequestID int

	uiNotifications      []uiNotification
	nextUINotificationID int
}

type chatEventMsg struct {
	runID           int
	conversationKey string
	event           chat.ChatEvent
}

type chatDoneMsg struct {
	runID           int
	conversationKey string
	conversationID  string
	err             error
}

type conversationStreamDoneMsg struct {
	runID           int
	conversationKey string
	err             error
}

type conversationStreamConnectedMsg struct {
	runID           int
	conversationKey string
	active          bool
}

type conversationStreamReconcileMsg struct {
	runID           int
	conversationKey string
	turn            int
	attempt         int
}

type conversationStreamReconnectMsg struct {
	conversationKey string
	attempt         int
}

type conversationStreamStableMsg struct {
	runID           int
	conversationKey string
}

type conversationHistoryRefreshMsg struct {
	runID   int
	turn    int
	attempt int
	// captionSeq is the last live caption received before the request.
	captionSeq uint64
	history    initialHistoryMsg
}

type initialHistoryMsg struct {
	conversationKey        string
	conversationID         string
	parentConversationID   string
	loaded                 bool
	entries                []chatEntry
	usage                  llmtypes.Usage
	cwd                    string
	title                  string
	updatedAt              time.Time
	profile                string
	provider               string
	model                  string
	reasoningEffort        string
	reasoningEffortOptions []string
	err                    error
}

type extensionLifecycleMsg struct {
	conversationKey string
	conversationID  string
	cwd             string
	err             error
}

type extensionShortcutDoneMsg struct {
	callID          int
	conversationKey string
	key             string
	extensionID     string
	matched         bool
	result          *extensions.ShortcutResult
	err             error
}

type transcriptRefreshMsg struct{}

type initializedMsg struct {
	config      Config
	err         error
	closeRunner func()
}

type slashCommandsMsg struct {
	conversationKey string
	conversationID  string
	profile         string
	cwd             string
	commands        []slashcommands.Command
	shortcuts       []extensions.Shortcut
	shortcutDigest  string
	extensionCount  *int
	extensionsOnly  bool
	remote          bool
	discoveryID     uint64
	readyDuration   time.Duration
	err             error
}

type messageHistoryMsg struct {
	conversationKey string
	cwd             string
	scopeCWD        string
	messages        []string
	remote          bool
	err             error
}

type messageHistorySavedMsg struct {
	conversationKey string
	err             error
}

type editorFinishedMsg struct {
	path string
	err  error
}

type remoteSteerMsg struct {
	conversationKey string
	message         string
	queued          bool
	err             error
}

type remoteStopMsg struct {
	conversationKey string
	err             error
}

type tuiSink struct {
	ch              chan<- tea.Msg
	runID           int
	conversationKey string
	done            <-chan struct{}
}

func (s tuiSink) Send(event chat.ChatEvent) error {
	select {
	case s.ch <- chatEventMsg{runID: s.runID, conversationKey: s.conversationKey, event: event}:
		return nil
	case <-s.done:
		return context.Canceled
	}
}

func (s tuiSink) ConversationStreamConnected(active bool) error {
	select {
	case s.ch <- conversationStreamConnectedMsg{runID: s.runID, conversationKey: s.conversationKey, active: active}:
		return nil
	case <-s.done:
		return context.Canceled
	}
}

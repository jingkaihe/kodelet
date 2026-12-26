package tui

import (
	"context"
	"sort"
	"strings"
	"sync"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/pkg/errors"
)

const (
	maxExtensionWidgetLines   = 10
	extensionWidgetScrollStep = 3
)

type extensionUIKey struct {
	owner           extensions.UIExtensionOwner
	conversationKey string
	id              string
}

type extensionWidgetOffsetKey struct {
	conversationKey string
	placement       string
}

type tuiExtensionWidget struct {
	key       extensionUIKey
	placement string
	frame     extensions.UIFrame
}

type extensionWidgetLine struct {
	key      extensionUIKey
	line     extensions.UIFrameLine
	header   bool
	expanded bool
}

type extensionSurfaceLayout struct {
	x      int
	y      int
	width  int
	height int
}

type tuiExtensionSurface struct {
	key           extensionUIKey
	source        extensions.UIExtensionSource
	options       extensions.UISurfaceOptions
	frame         extensions.UIFrame
	layout        extensionSurfaceLayout
	openOrdinal   uint64
	eventSequence uint64
}

type pendingExtensionWidget struct {
	widget tuiExtensionWidget
	remove bool
}

type pendingExtensionSurface struct {
	surface tuiExtensionSurface
	opened  bool
	remove  bool
}

type extensionUIBatch struct {
	cleanups []extensions.UIExtensionOwner
	widgets  []pendingExtensionWidget
	surfaces []pendingExtensionSurface
}

type extensionUIFlushMsg struct{}

type extensionUITransportErrorMsg struct {
	owner extensions.UIExtensionOwner
}

type extensionUITranscriptMsg struct {
	owner           extensions.UIExtensionOwner
	conversationKey string
	title           string
	message         string
}

type tuiExtensionUIHost struct {
	mu                 sync.Mutex
	surfaceLifecycleMu sync.Mutex

	ch   chan<- tea.Msg
	done <-chan struct{}

	flushQueued bool
	closed      map[extensions.UIExtensionOwner]struct{}
	cleanups    map[extensions.UIExtensionOwner]struct{}
	widgets     map[extensionUIKey]tuiExtensionWidget
	surfaces    map[extensionUIKey]tuiExtensionSurface
	pendingW    map[extensionUIKey]pendingExtensionWidget
	pendingS    map[extensionUIKey]pendingExtensionSurface
	widgetSeq   map[extensionUIKey]uint64
	surfaceSeq  map[extensionUIKey]uint64
	openOrdinal uint64
}

func newTUIExtensionUIHost(ch chan<- tea.Msg, done <-chan struct{}) *tuiExtensionUIHost {
	return &tuiExtensionUIHost{
		ch:         ch,
		done:       done,
		closed:     map[extensions.UIExtensionOwner]struct{}{},
		cleanups:   map[extensions.UIExtensionOwner]struct{}{},
		widgets:    map[extensionUIKey]tuiExtensionWidget{},
		surfaces:   map[extensionUIKey]tuiExtensionSurface{},
		pendingW:   map[extensionUIKey]pendingExtensionWidget{},
		pendingS:   map[extensionUIKey]pendingExtensionSurface{},
		widgetSeq:  map[extensionUIKey]uint64{},
		surfaceSeq: map[extensionUIKey]uint64{},
	}
}

func (h *tuiExtensionUIHost) AppendTranscript(ctx context.Context, source extensions.UIExtensionSource, request extensions.UITranscriptAppendRequest) (extensions.UITranscriptAppendResponse, error) {
	if source == nil {
		return extensions.UITranscriptAppendResponse{}, errors.New("extension UI source is required")
	}
	owner := source.ExtensionUIOwner()
	if strings.TrimSpace(owner.ExtensionID) == "" || owner.Generation == 0 {
		return extensions.UITranscriptAppendResponse{}, errors.New("extension UI owner is invalid")
	}
	title := sanitizeExtensionTranscriptText(request.Title)
	message := sanitizeExtensionTranscriptText(request.Message)
	if strings.TrimSpace(title) == "" && strings.TrimSpace(message) == "" {
		return extensions.UITranscriptAppendResponse{}, errors.New("extension transcript entry is empty")
	}
	conversationKey := extensionUIRequestScope(ctx, request.ScopeID)
	if conversationKey == "" {
		return extensions.UITranscriptAppendResponse{Reason: "extension transcript requires a conversation scope"}, nil
	}

	h.mu.Lock()
	if _, closed := h.closed[owner]; closed {
		h.mu.Unlock()
		return extensions.UITranscriptAppendResponse{Reason: "extension process generation is closed"}, nil
	}
	h.mu.Unlock()

	select {
	case <-ctx.Done():
		return extensions.UITranscriptAppendResponse{}, ctx.Err()
	case <-h.done:
		return extensions.UITranscriptAppendResponse{Reason: "extension UI host is closed"}, nil
	case h.ch <- extensionUITranscriptMsg{owner: owner, conversationKey: conversationKey, title: title, message: message}:
		return extensions.UITranscriptAppendResponse{Accepted: true}, nil
	}
}

func (h *tuiExtensionUIHost) SetWidget(ctx context.Context, source extensions.UIExtensionSource, request extensions.UIWidgetSetRequest) (extensions.UIFrameResponse, error) {
	key, err := extensionUIRequestKey(ctx, source, request.ScopeID, request.ID)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	placement, err := extensions.NormalizeWidgetPlacement(request.Placement)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	if err := extensions.ValidateUISequence(request.Frame.Sequence); err != nil {
		return extensions.UIFrameResponse{}, err
	}

	h.mu.Lock()
	if key, err = resolveExtensionUIRequestKey(ctx, key, h.widgets); err != nil {
		h.mu.Unlock()
		return extensions.UIFrameResponse{}, err
	}
	latest := h.widgetSeq[key]
	if _, closed := h.closed[key.owner]; closed {
		h.mu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "extension process is closed"}, nil
	}
	if request.Frame.Sequence <= latest {
		h.mu.Unlock()
		return staleUIFrameResponse(latest), nil
	}
	widget := tuiExtensionWidget{key: key, placement: placement, frame: request.Frame}
	h.widgetSeq[key] = request.Frame.Sequence
	h.widgets[key] = widget
	h.pendingW[key] = pendingExtensionWidget{widget: widget}
	queue := h.queueFlushLocked()
	h.mu.Unlock()
	if queue {
		if err := h.enqueueFlush(); err != nil {
			return extensions.UIFrameResponse{}, err
		}
	}
	return extensions.UIFrameResponse{Accepted: true, LatestSequence: request.Frame.Sequence}, nil
}

func (h *tuiExtensionUIHost) UpdateWidget(ctx context.Context, source extensions.UIExtensionSource, request extensions.UIWidgetFrameRequest) (extensions.UIFrameResponse, error) {
	key, err := extensionUIRequestKey(ctx, source, request.ScopeID, request.ID)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	if err := extensions.ValidateUISequence(request.Frame.Sequence); err != nil {
		return extensions.UIFrameResponse{}, err
	}

	h.mu.Lock()
	if key, err = resolveExtensionUIRequestKey(ctx, key, h.widgets); err != nil {
		h.mu.Unlock()
		return extensions.UIFrameResponse{}, err
	}
	latest := h.widgetSeq[key]
	if _, closed := h.closed[key.owner]; closed {
		h.mu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "extension process is closed"}, nil
	}
	widget, exists := h.widgets[key]
	if !exists {
		h.mu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "widget is not open"}, nil
	}
	if request.Frame.Sequence <= latest {
		h.mu.Unlock()
		return staleUIFrameResponse(latest), nil
	}
	widget.frame = request.Frame
	h.widgetSeq[key] = request.Frame.Sequence
	h.widgets[key] = widget
	h.pendingW[key] = pendingExtensionWidget{widget: widget}
	queue := h.queueFlushLocked()
	h.mu.Unlock()
	if queue {
		if err := h.enqueueFlush(); err != nil {
			return extensions.UIFrameResponse{}, err
		}
	}
	return extensions.UIFrameResponse{Accepted: true, LatestSequence: request.Frame.Sequence}, nil
}

func (h *tuiExtensionUIHost) RemoveWidget(ctx context.Context, source extensions.UIExtensionSource, request extensions.UIWidgetRemoveRequest) (extensions.UIFrameResponse, error) {
	key, err := extensionUIRequestKey(ctx, source, request.ScopeID, request.ID)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	if err := extensions.ValidateUISequence(request.Sequence); err != nil {
		return extensions.UIFrameResponse{}, err
	}

	h.mu.Lock()
	if key, err = resolveExtensionUIRequestKey(ctx, key, h.widgets); err != nil {
		h.mu.Unlock()
		return extensions.UIFrameResponse{}, err
	}
	latest := h.widgetSeq[key]
	if request.Sequence <= latest {
		h.mu.Unlock()
		return staleUIFrameResponse(latest), nil
	}
	h.widgetSeq[key] = request.Sequence
	delete(h.widgets, key)
	h.pendingW[key] = pendingExtensionWidget{widget: tuiExtensionWidget{key: key}, remove: true}
	queue := h.queueFlushLocked()
	h.mu.Unlock()
	if queue {
		if err := h.enqueueFlush(); err != nil {
			return extensions.UIFrameResponse{}, err
		}
	}
	return extensions.UIFrameResponse{Accepted: true, LatestSequence: request.Sequence}, nil
}

func (h *tuiExtensionUIHost) OpenSurface(ctx context.Context, source extensions.UIExtensionSource, request extensions.UISurfaceOpenRequest) (extensions.UIFrameResponse, error) {
	key, err := extensionUIRequestKey(ctx, source, request.ScopeID, request.ID)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	if err := extensions.ValidateUISequence(request.Frame.Sequence); err != nil {
		return extensions.UIFrameResponse{}, err
	}
	anchor, err := extensions.NormalizeSurfaceAnchor(request.Options.Anchor)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	request.Options.Anchor = anchor

	h.surfaceLifecycleMu.Lock()
	h.mu.Lock()
	if key, err = resolveExtensionUIRequestKey(ctx, key, h.surfaces); err != nil {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{}, err
	}
	latest := h.surfaceSeq[key]
	if _, closed := h.closed[key.owner]; closed {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "extension process is closed"}, nil
	}
	if request.Frame.Sequence <= latest {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return staleUIFrameResponse(latest), nil
	}
	h.openOrdinal++
	surface := tuiExtensionSurface{key: key, source: source, options: request.Options, frame: request.Frame, openOrdinal: h.openOrdinal}
	h.surfaces[key] = surface
	h.mu.Unlock()

	extensions.PrepareUISurfaceEventLifecycle(source, key.conversationKey, request.ID, surface.openOrdinal)

	h.mu.Lock()
	if _, closed := h.closed[key.owner]; closed {
		latest = h.surfaceSeq[key]
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "extension process is closed"}, nil
	}
	h.surfaceSeq[key] = request.Frame.Sequence
	h.pendingS[key] = pendingExtensionSurface{surface: surface, opened: true}
	queue := h.queueFlushLocked()
	h.mu.Unlock()
	h.surfaceLifecycleMu.Unlock()
	if queue {
		if err := h.enqueueFlush(); err != nil {
			return extensions.UIFrameResponse{}, err
		}
	}
	return extensions.UIFrameResponse{Accepted: true, LatestSequence: request.Frame.Sequence}, nil
}

func (h *tuiExtensionUIHost) UpdateSurface(ctx context.Context, source extensions.UIExtensionSource, request extensions.UISurfaceFrameRequest) (extensions.UIFrameResponse, error) {
	key, err := extensionUIRequestKey(ctx, source, request.ScopeID, request.ID)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	if err := extensions.ValidateUISequence(request.Frame.Sequence); err != nil {
		return extensions.UIFrameResponse{}, err
	}

	h.surfaceLifecycleMu.Lock()
	h.mu.Lock()
	if key, err = resolveExtensionUIRequestKey(ctx, key, h.surfaces); err != nil {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{}, err
	}
	latest := h.surfaceSeq[key]
	if _, closed := h.closed[key.owner]; closed {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "extension process is closed"}, nil
	}
	surface, exists := h.surfaces[key]
	if !exists {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "surface is not open"}, nil
	}
	if request.Frame.Sequence <= latest {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return staleUIFrameResponse(latest), nil
	}
	surface.frame = request.Frame
	h.surfaceSeq[key] = request.Frame.Sequence
	h.surfaces[key] = surface
	pending := h.pendingS[key]
	pending.surface = surface
	h.pendingS[key] = pending
	queue := h.queueFlushLocked()
	h.mu.Unlock()
	h.surfaceLifecycleMu.Unlock()
	if queue {
		if err := h.enqueueFlush(); err != nil {
			return extensions.UIFrameResponse{}, err
		}
	}
	return extensions.UIFrameResponse{Accepted: true, LatestSequence: request.Frame.Sequence}, nil
}

func (h *tuiExtensionUIHost) CloseSurface(ctx context.Context, source extensions.UIExtensionSource, request extensions.UISurfaceCloseRequest) (extensions.UIFrameResponse, error) {
	key, err := extensionUIRequestKey(ctx, source, request.ScopeID, request.ID)
	if err != nil {
		return extensions.UIFrameResponse{}, err
	}
	if err := extensions.ValidateUISequence(request.Sequence); err != nil {
		return extensions.UIFrameResponse{}, err
	}

	h.surfaceLifecycleMu.Lock()
	h.mu.Lock()
	if key, err = resolveExtensionUIRequestKey(ctx, key, h.surfaces); err != nil {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{}, err
	}
	latest := h.surfaceSeq[key]
	if request.Sequence <= latest {
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return staleUIFrameResponse(latest), nil
	}
	h.openOrdinal++
	delete(h.surfaces, key)
	lifecycle := h.openOrdinal
	h.mu.Unlock()

	extensions.PrepareUISurfaceEventLifecycle(source, key.conversationKey, request.ID, lifecycle)

	h.mu.Lock()
	if _, closed := h.closed[key.owner]; closed {
		latest = h.surfaceSeq[key]
		h.mu.Unlock()
		h.surfaceLifecycleMu.Unlock()
		return extensions.UIFrameResponse{LatestSequence: latest, Reason: "extension process is closed"}, nil
	}
	h.surfaceSeq[key] = request.Sequence
	h.pendingS[key] = pendingExtensionSurface{surface: tuiExtensionSurface{key: key}, remove: true}
	queue := h.queueFlushLocked()
	h.mu.Unlock()
	h.surfaceLifecycleMu.Unlock()
	if queue {
		if err := h.enqueueFlush(); err != nil {
			return extensions.UIFrameResponse{}, err
		}
	}
	return extensions.UIFrameResponse{Accepted: true, LatestSequence: request.Sequence}, nil
}

func (h *tuiExtensionUIHost) CleanupExtensionUI(owner extensions.UIExtensionOwner) {
	if h == nil || owner.Generation == 0 {
		return
	}
	h.mu.Lock()
	if _, exists := h.closed[owner]; exists {
		h.mu.Unlock()
		return
	}
	h.closed[owner] = struct{}{}
	h.cleanups[owner] = struct{}{}
	for key := range h.widgets {
		if key.owner == owner {
			delete(h.widgets, key)
			delete(h.pendingW, key)
		}
	}
	for key := range h.surfaces {
		if key.owner == owner {
			delete(h.surfaces, key)
			delete(h.pendingS, key)
		}
	}
	queue := h.queueFlushLocked()
	h.mu.Unlock()
	if queue {
		_ = h.enqueueFlush()
	}
}

func (h *tuiExtensionUIHost) queueFlushLocked() bool {
	if h.flushQueued {
		return false
	}
	h.flushQueued = true
	return true
}

func (h *tuiExtensionUIHost) enqueueFlush() error {
	if h == nil || h.ch == nil {
		return errors.New("TUI extension UI is not available")
	}
	msg := extensionUIFlushMsg{}
	select {
	case h.ch <- msg:
		return nil
	case <-h.done:
		return context.Canceled
	}
}

func (h *tuiExtensionUIHost) drain() extensionUIBatch {
	h.mu.Lock()
	defer h.mu.Unlock()

	batch := extensionUIBatch{
		cleanups: make([]extensions.UIExtensionOwner, 0, len(h.cleanups)),
		widgets:  make([]pendingExtensionWidget, 0, len(h.pendingW)),
		surfaces: make([]pendingExtensionSurface, 0, len(h.pendingS)),
	}
	for owner := range h.cleanups {
		batch.cleanups = append(batch.cleanups, owner)
	}
	for _, widget := range h.pendingW {
		batch.widgets = append(batch.widgets, widget)
	}
	for _, surface := range h.pendingS {
		batch.surfaces = append(batch.surfaces, surface)
	}
	clear(h.cleanups)
	clear(h.pendingW)
	clear(h.pendingS)
	h.flushQueued = false

	sort.Slice(batch.cleanups, func(i, j int) bool {
		return extensionUIOwnerLess(batch.cleanups[i], batch.cleanups[j])
	})
	sort.Slice(batch.widgets, func(i, j int) bool {
		return extensionUIKeyLess(batch.widgets[i].widget.key, batch.widgets[j].widget.key)
	})
	sort.Slice(batch.surfaces, func(i, j int) bool {
		if batch.surfaces[i].opened != batch.surfaces[j].opened {
			return !batch.surfaces[i].opened
		}
		if batch.surfaces[i].opened && batch.surfaces[i].surface.openOrdinal != batch.surfaces[j].surface.openOrdinal {
			return batch.surfaces[i].surface.openOrdinal < batch.surfaces[j].surface.openOrdinal
		}
		return extensionUIKeyLess(batch.surfaces[i].surface.key, batch.surfaces[j].surface.key)
	})
	return batch
}

func extensionUIRequestKey(ctx context.Context, source extensions.UIExtensionSource, scopeID, id string) (extensionUIKey, error) {
	if source == nil {
		return extensionUIKey{}, errors.New("extension UI source is required")
	}
	if err := extensions.ValidateUIObjectID(id); err != nil {
		return extensionUIKey{}, err
	}
	owner := source.ExtensionUIOwner()
	if strings.TrimSpace(owner.ExtensionID) == "" || owner.Generation == 0 {
		return extensionUIKey{}, errors.New("extension UI source is not running")
	}
	return extensionUIKey{owner: owner, conversationKey: extensionUIRequestScope(ctx, scopeID), id: id}, nil
}

func extensionUIRequestScope(ctx context.Context, scopeID string) string {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID != "" || !extensions.ExtensionUIHasImplicitScope(ctx) {
		return scopeID
	}
	return tuiConversationKeyFromContext(ctx)
}

// Persistent surface updates can outlive the request that opened the surface,
// so a context-free update may need to recover the established conversation
// scope. The SDK permits one active surface per owner and ID; widgets normally
// remain request-scoped, but use the same fallback for compatibility with older
// SDKs that sent persistent UI calls without a parent request ID.
func resolveExtensionUIRequestKey[T any](ctx context.Context, key extensionUIKey, objects map[extensionUIKey]T) (extensionUIKey, error) {
	if key.conversationKey != "" || !extensions.ExtensionUIHasImplicitScope(ctx) {
		return key, nil
	}

	var match extensionUIKey
	found := false
	for candidate := range objects {
		if candidate.owner != key.owner || candidate.id != key.id {
			continue
		}
		if found {
			return extensionUIKey{}, errors.Errorf("extension UI scope is ambiguous for %q", key.id)
		}
		match = candidate
		found = true
	}
	if found {
		return match, nil
	}
	return key, nil
}

func staleUIFrameResponse(latest uint64) extensions.UIFrameResponse {
	return extensions.UIFrameResponse{LatestSequence: latest, Reason: "stale sequence"}
}

func extensionUIOwnerLess(left, right extensions.UIExtensionOwner) bool {
	if left.ExtensionID != right.ExtensionID {
		return left.ExtensionID < right.ExtensionID
	}
	return left.Generation < right.Generation
}

func extensionUIKeyLess(left, right extensionUIKey) bool {
	if left.owner != right.owner {
		return extensionUIOwnerLess(left.owner, right.owner)
	}
	if left.conversationKey != right.conversationKey {
		return left.conversationKey < right.conversationKey
	}
	return left.id < right.id
}

func (m *model) applyExtensionUIBatch(batch extensionUIBatch) tea.Cmd {
	if m.extensionWidgets == nil {
		m.extensionWidgets = map[extensionUIKey]tuiExtensionWidget{}
	}
	if m.expandedWidgets == nil {
		m.expandedWidgets = map[extensionUIKey]bool{}
	}
	if m.extensionSurfaces == nil {
		m.extensionSurfaces = map[extensionUIKey]tuiExtensionSurface{}
	}
	oldFocusKey, oldFocused := m.focusedExtensionSurfaceKey()
	var oldFocus tuiExtensionSurface
	if oldFocused {
		oldFocus = m.extensionSurfaces[oldFocusKey]
	}
	widgetOrderChanged := false

	for _, owner := range batch.cleanups {
		for key := range m.extensionWidgets {
			if key.owner == owner {
				delete(m.extensionWidgets, key)
				delete(m.expandedWidgets, key)
				widgetOrderChanged = true
			}
		}
		for key := range m.extensionSurfaces {
			if key.owner == owner {
				delete(m.extensionSurfaces, key)
				m.removeExtensionSurfaceOrder(key)
			}
		}
	}
	for _, mutation := range batch.widgets {
		widgetOrderChanged = true
		if mutation.remove {
			delete(m.extensionWidgets, mutation.widget.key)
			delete(m.expandedWidgets, mutation.widget.key)
			continue
		}
		m.extensionWidgets[mutation.widget.key] = mutation.widget
	}
	if widgetOrderChanged {
		m.rebuildExtensionWidgetOrder()
	}
	m.clampExtensionWidgetScrollOffsets()
	for _, mutation := range batch.surfaces {
		key := mutation.surface.key
		if mutation.remove {
			delete(m.extensionSurfaces, key)
			m.removeExtensionSurfaceOrder(key)
			continue
		}
		current, exists := m.extensionSurfaces[key]
		if exists && !mutation.opened {
			mutation.surface.eventSequence = current.eventSequence
			mutation.surface.layout = current.layout
		}
		m.extensionSurfaces[key] = mutation.surface
		if mutation.opened || !exists {
			m.removeExtensionSurfaceOrder(key)
			m.extensionSurfaceOrder = append(m.extensionSurfaceOrder, key)
		}
	}

	m.resize()
	cmds := m.updateExtensionSurfaceLayouts()
	cmds = append(cmds, m.extensionSurfaceFocusTransitionCommands(oldFocusKey, oldFocused, oldFocus)...)
	m.refreshViewport(false)
	return tea.Sequence(cmds...)
}

func (m *model) extensionSurfaceFocusTransitionCommands(oldFocusKey extensionUIKey, oldFocused bool, oldFocus tuiExtensionSurface) []tea.Cmd {
	newFocusKey, newFocused := m.focusedExtensionSurfaceKey()
	newFocus := tuiExtensionSurface{}
	if newFocused {
		newFocus = m.extensionSurfaces[newFocusKey]
	}
	focusChanged := oldFocused != newFocused || oldFocusKey != newFocusKey || (oldFocused && newFocused && oldFocus.openOrdinal != newFocus.openOrdinal)
	if !focusChanged {
		return nil
	}

	cmds := []tea.Cmd{}
	if oldFocused {
		if current, stillOpen := m.extensionSurfaces[oldFocusKey]; stillOpen && current.openOrdinal == oldFocus.openOrdinal {
			cmds = append(cmds, m.nextExtensionSurfaceInputCmd(oldFocusKey, current, extensions.UISurfaceInputBlur, "", "", false, false, false, nil))
		}
	}
	if newFocused {
		surface := m.extensionSurfaces[newFocusKey]
		cmds = append(cmds, m.nextExtensionSurfaceInputCmd(newFocusKey, surface, extensions.UISurfaceInputFocus, "", "", false, false, false, nil))
	}
	return cmds
}

func (m *model) removeExtensionSurfaceOrder(key extensionUIKey) {
	for index, candidate := range m.extensionSurfaceOrder {
		if candidate != key {
			continue
		}
		m.extensionSurfaceOrder = append(m.extensionSurfaceOrder[:index], m.extensionSurfaceOrder[index+1:]...)
		return
	}
}

func (m model) focusedExtensionSurfaceKey() (extensionUIKey, bool) {
	if (m.conversationState != nil && m.activeUIPrompt != nil) || m.conversationPicker != nil || m.infoDialogOpen() {
		return extensionUIKey{}, false
	}
	for index := len(m.extensionSurfaceOrder) - 1; index >= 0; index-- {
		key := m.extensionSurfaceOrder[index]
		surface, ok := m.extensionSurfaces[key]
		if ok && m.extensionUIKeyVisible(key) && !surface.options.NonCapturing {
			return key, true
		}
	}
	return extensionUIKey{}, false
}

func (m model) extensionUIKeyVisible(key extensionUIKey) bool {
	// Fresh tabs retain their local key after receiving a saved conversation ID.
	// Runner UI uses the saved ID, including on input and resize messages.
	return key.conversationKey == "" || key.conversationKey == m.activeConversationKey ||
		(m.conversationState != nil && key.conversationKey == m.conversationID)
}

func (m *model) routeExtensionSurfaceKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	key, ok := m.focusedExtensionSurfaceKey()
	if !ok {
		return nil, false
	}
	surface := m.extensionSurfaces[key]
	keyName, text := extensionSurfaceKeyInput(msg)
	alt := msg.Mod.Contains(tea.ModAlt)
	shift := strings.Contains(keyName, "shift+")
	ctrl := strings.Contains(keyName, "ctrl+")
	return m.nextExtensionSurfaceInputCmd(key, surface, extensions.UISurfaceInputKey, keyName, text, alt, shift, ctrl, nil), true
}

func extensionSurfaceKeyInput(msg tea.KeyPressMsg) (string, string) {
	alt := msg.Mod.Contains(tea.ModAlt)
	ctrl := msg.Mod.Contains(tea.ModCtrl)
	if msg.Code == tea.KeySpace || msg.Text == " " {
		name := " "
		if ctrl {
			name = "ctrl+@"
		}
		if alt {
			name = "alt+" + name
		}
		return name, ""
	}

	if name, ok := extensionSurfaceV1ControlAlias(msg); ok {
		if alt {
			name = "alt+" + name
		}
		return name, ""
	}

	if text := extensionSurfacePrintableText(msg); text != "" {
		name := text
		if alt {
			name = "alt+" + name
		}
		return name, text
	}

	name := msg.Keystroke()
	if alt {
		name = strings.Replace(name, "alt+", "", 1)
		name = "alt+" + name
	}
	return name, ""
}

func extensionSurfacePrintableText(msg tea.KeyPressMsg) string {
	if msg.Text != "" {
		return msg.Text
	}
	if msg.Mod.Contains(tea.ModCtrl) || msg.Code < ' ' || msg.Code > unicode.MaxRune || !unicode.IsPrint(msg.Code) {
		return ""
	}

	code := msg.Code
	if msg.Mod.Contains(tea.ModShift) {
		if msg.ShiftedCode != 0 {
			code = msg.ShiftedCode
		} else if unicode.IsLetter(code) {
			code = unicode.ToUpper(code)
		}
	}
	return string(code)
}

func extensionSurfaceV1ControlAlias(msg tea.KeyPressMsg) (string, bool) {
	if !msg.Mod.Contains(tea.ModCtrl) {
		return "", false
	}

	code := unicode.ToLower(msg.Code)
	shiftedCode := unicode.ToLower(msg.ShiftedCode)
	switch {
	case code == 'i':
		return "tab", true
	case code == 'm':
		return "enter", true
	case code == '[' || shiftedCode == '[' || shiftedCode == '{':
		return "esc", true
	case code == '?' || shiftedCode == '?' || code == '/' && msg.Mod.Contains(tea.ModShift):
		return "backspace", true
	}
	return "", false
}

func (m *model) routeExtensionSurfaceMouse(msg tea.MouseMsg) (tea.Cmd, bool) {
	event := msg.Mouse()
	key, surface, ok := m.extensionSurfaceAt(event.X, event.Y)
	if !ok {
		return nil, false
	}
	alt := event.Mod.Contains(tea.ModAlt)
	shift := event.Mod.Contains(tea.ModShift)
	ctrl := event.Mod.Contains(tea.ModCtrl)
	mouse := &extensions.UISurfaceMouseEvent{
		X:      event.X - tuiLeftMargin - surface.layout.x,
		Y:      event.Y - surface.layout.y,
		Button: extensionMouseButton(event.Button),
		Action: extensionMouseAction(msg),
		Shift:  shift,
		Alt:    alt,
		Ctrl:   ctrl,
	}
	return m.nextExtensionSurfaceInputCmd(key, surface, extensions.UISurfaceInputMouse, "", "", alt, shift, ctrl, mouse), true
}

// extensionSurfaceAt returns the topmost visible surface at a screen position.
func (m model) extensionSurfaceAt(screenX, screenY int) (extensionUIKey, tuiExtensionSurface, bool) {
	x := screenX - tuiLeftMargin
	for index := len(m.extensionSurfaceOrder) - 1; index >= 0; index-- {
		key := m.extensionSurfaceOrder[index]
		surface, ok := m.extensionSurfaces[key]
		if ok && m.extensionUIKeyVisible(key) &&
			x >= surface.layout.x && x < surface.layout.x+surface.layout.width &&
			screenY >= surface.layout.y && screenY < surface.layout.y+surface.layout.height {
			return key, surface, true
		}
	}
	return extensionUIKey{}, tuiExtensionSurface{}, false
}

func (m *model) nextExtensionSurfaceInputCmd(key extensionUIKey, surface tuiExtensionSurface, kind, keyName, text string, alt, shift, ctrl bool, mouse *extensions.UISurfaceMouseEvent) tea.Cmd {
	surface.eventSequence++
	m.extensionSurfaces[key] = surface
	request := extensions.UISurfaceInputNotification{
		ScopeID:  surface.key.conversationKey,
		ID:       surface.key.id,
		Sequence: surface.eventSequence,
		Kind:     kind,
		Key:      keyName,
		Text:     text,
		Alt:      alt,
		Shift:    shift,
		Ctrl:     ctrl,
		Mouse:    mouse,
	}
	return notifyExtensionSurfaceCmd(m.extensionUI, surface, extensions.UISurfaceInputMethod, request)
}

func (m *model) updateExtensionSurfaceLayouts() []tea.Cmd {
	cmds := []tea.Cmd{}
	for _, key := range m.extensionSurfaceOrder {
		surface, ok := m.extensionSurfaces[key]
		if !ok || !m.extensionUIKeyVisible(key) {
			continue
		}
		layout := m.resolveExtensionSurfaceLayout(surface)
		if layout == surface.layout {
			continue
		}
		surface.layout = layout
		surface.eventSequence++
		m.extensionSurfaces[key] = surface
		request := extensions.UISurfaceResizeNotification{
			ScopeID:  key.conversationKey,
			ID:       key.id,
			Sequence: surface.eventSequence,
			Width:    layout.width,
			Height:   layout.height,
		}
		cmds = append(cmds, notifyExtensionSurfaceCmd(m.extensionUI, surface, extensions.UISurfaceResizeMethod, request))
	}
	return cmds
}

func notifyExtensionSurfaceCmd(host *tuiExtensionUIHost, surface tuiExtensionSurface, method string, request any) tea.Cmd {
	return func() tea.Msg {
		if surface.source == nil {
			return extensionUITransportErrorMsg{owner: surface.key.owner}
		}
		if host != nil && !host.isCurrentSurfaceLifecycle(surface.key, surface.openOrdinal) {
			return nil
		}
		if surface.source.ExtensionUIOwner() != surface.key.owner {
			return extensionUITransportErrorMsg{owner: surface.key.owner}
		}
		if err := extensions.NotifyUISurfaceEvent(context.Background(), surface.source, surface.openOrdinal, method, request); err != nil {
			return extensionUITransportErrorMsg{owner: surface.key.owner}
		}
		return nil
	}
}

func (h *tuiExtensionUIHost) isCurrentSurfaceLifecycle(key extensionUIKey, openOrdinal uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	surface, ok := h.surfaces[key]
	return ok && surface.openOrdinal == openOrdinal
}

func (m model) resolveExtensionSurfaceLayout(surface tuiExtensionSurface) extensionSurfaceLayout {
	margin := surface.options.Margin
	totalWidth := max(1, m.contentWidth())
	totalHeight := max(1, m.height)
	margin.Left = min(max(0, margin.Left), totalWidth-1)
	margin.Right = min(max(0, margin.Right), totalWidth-margin.Left-1)
	margin.Top = min(max(0, margin.Top), totalHeight-1)
	margin.Bottom = min(max(0, margin.Bottom), totalHeight-margin.Top-1)
	availableWidth := totalWidth - margin.Left - margin.Right
	availableHeight := totalHeight - margin.Top - margin.Bottom
	contentHeight := max(1, min(len(surface.frame.Lines), availableHeight))
	width := resolveExtensionSize(surface.options.Width, availableWidth, min(80, availableWidth))
	height := resolveExtensionSize(surface.options.Height, availableHeight, contentHeight)
	if surface.options.MaxWidth.Set {
		width = min(width, resolveExtensionSize(surface.options.MaxWidth, availableWidth, availableWidth))
	}
	if surface.options.MaxHeight.Set {
		height = min(height, resolveExtensionSize(surface.options.MaxHeight, availableHeight, availableHeight))
	}
	width = max(1, min(width, availableWidth))
	height = max(1, min(height, availableHeight))

	x := margin.Left
	y := margin.Top
	switch surface.options.Anchor {
	case extensions.UISurfaceAnchorTop:
		x += (availableWidth - width) / 2
	case extensions.UISurfaceAnchorTopRight:
		x += availableWidth - width
	case extensions.UISurfaceAnchorLeft:
		y += (availableHeight - height) / 2
	case extensions.UISurfaceAnchorRight:
		x += availableWidth - width
		y += (availableHeight - height) / 2
	case extensions.UISurfaceAnchorBottomLeft:
		y += availableHeight - height
	case extensions.UISurfaceAnchorBottom:
		x += (availableWidth - width) / 2
		y += availableHeight - height
	case extensions.UISurfaceAnchorBottomRight:
		x += availableWidth - width
		y += availableHeight - height
	case extensions.UISurfaceAnchorCenter:
		x += (availableWidth - width) / 2
		y += (availableHeight - height) / 2
	}
	x = max(margin.Left, min(x+surface.options.OffsetX, margin.Left+availableWidth-width))
	y = max(margin.Top, min(y+surface.options.OffsetY, margin.Top+availableHeight-height))
	return extensionSurfaceLayout{x: x, y: y, width: width, height: height}
}

func resolveExtensionSize(value extensions.UISizeValue, available, fallback int) int {
	if !value.Set {
		return fallback
	}
	if value.Cells > 0 {
		return value.Cells
	}
	return max(1, int(float64(available)*value.Percent/100))
}

func (m model) extensionWidgetsHeight(placement string) int {
	return min(m.extensionWidgetLineCount(placement), maxExtensionWidgetLines)
}

func (m model) renderExtensionWidgets(placement string) string {
	width := m.contentWidth()
	offset := min(m.extensionWidgetScrollOffset(placement), max(0, m.extensionWidgetLineCount(placement)-maxExtensionWidgetLines))
	lines := make([]string, 0, maxExtensionWidgetLines)
	index := 0
	m.walkExtensionWidgetLines(placement, func(line extensionWidgetLine) bool {
		if index < offset {
			index++
			return true
		}
		lines = append(lines, renderExtensionWidgetLine(line, width))
		return len(lines) < maxExtensionWidgetLines
	})
	return strings.Join(lines, "\n")
}

func (m model) extensionWidgetLineCount(placement string) int {
	count := 0
	for key, widget := range m.extensionWidgets {
		if !m.extensionUIKeyVisible(key) || widget.placement != placement || len(widget.frame.Lines) == 0 {
			continue
		}
		count++
		if m.expandedWidgets[key] {
			count += len(widget.frame.Lines) - 1
		}
	}
	return count
}

func (m model) extensionWidgetLineAt(placement string, target int) (extensionWidgetLine, bool) {
	index := 0
	var targetLine extensionWidgetLine
	found := false
	m.walkExtensionWidgetLines(placement, func(line extensionWidgetLine) bool {
		if index == target {
			targetLine = line
			found = true
			return false
		}
		index++
		return true
	})
	return targetLine, found
}

func (m model) walkExtensionWidgetLines(placement string, visit func(extensionWidgetLine) bool) {
	for _, key := range m.widgetOrder {
		widget, ok := m.extensionWidgets[key]
		if !ok || !m.extensionUIKeyVisible(key) || widget.placement != placement {
			continue
		}
		if len(widget.frame.Lines) == 0 {
			continue
		}
		foldable := len(widget.frame.Lines) > 1
		collapsed := foldable && !m.expandedWidgets[widget.key]
		if !visit(extensionWidgetLine{
			key:      widget.key,
			line:     widget.frame.Lines[0],
			header:   foldable,
			expanded: !collapsed,
		}) {
			return
		}
		if !collapsed {
			for _, line := range widget.frame.Lines[1:] {
				if !visit(extensionWidgetLine{key: widget.key, line: line}) {
					return
				}
			}
		}
	}
}

func (m model) extensionWidgetScrollOffset(placement string) int {
	return max(0, m.widgetOffsets[m.extensionWidgetOffsetKey(placement)])
}

func (m model) extensionWidgetOffsetKey(placement string) extensionWidgetOffsetKey {
	return extensionWidgetOffsetKey{conversationKey: m.activeConversationKey, placement: placement}
}

func (m *model) clampExtensionWidgetScrollOffsets() {
	if m.widgetOffsets == nil {
		m.widgetOffsets = map[extensionWidgetOffsetKey]int{}
	}
	for _, placement := range []string{extensions.UIWidgetPlacementAboveComposer, extensions.UIWidgetPlacementBelowComposer} {
		maximum := max(0, m.extensionWidgetLineCount(placement)-maxExtensionWidgetLines)
		m.widgetOffsets[m.extensionWidgetOffsetKey(placement)] = min(m.extensionWidgetScrollOffset(placement), maximum)
	}
}

func (m *model) routeExtensionWidgetMouse(msg tea.MouseMsg) bool {
	if mouseActionFor(msg) != tuiMouseActionPress {
		return false
	}
	event := msg.Mouse()
	if event.Button != tea.MouseLeft && event.Button != tea.MouseWheelUp && event.Button != tea.MouseWheelDown {
		return false
	}
	if event.Mod.Contains(tea.ModShift) && event.Button != tea.MouseLeft {
		return false
	}
	if event.X < tuiLeftMargin || event.X >= tuiLeftMargin+m.contentWidth() {
		return false
	}

	aboveHeight := m.extensionWidgetsHeight(extensions.UIWidgetPlacementAboveComposer)
	aboveTop := m.composerTopY() - aboveHeight
	belowTop := aboveTop + aboveHeight + inputHeight + 2
	belowHeight := m.extensionWidgetsHeight(extensions.UIWidgetPlacementBelowComposer)
	placement := ""
	row := 0
	switch {
	case event.Y >= aboveTop && event.Y < aboveTop+aboveHeight:
		placement = extensions.UIWidgetPlacementAboveComposer
		row = event.Y - aboveTop
	case event.Y >= belowTop && event.Y < belowTop+belowHeight:
		placement = extensions.UIWidgetPlacementBelowComposer
		row = event.Y - belowTop
	default:
		return false
	}

	maximum := max(0, m.extensionWidgetLineCount(placement)-maxExtensionWidgetLines)
	offset := min(m.extensionWidgetScrollOffset(placement), maximum)
	if event.Button == tea.MouseLeft {
		line, ok := m.extensionWidgetLineAt(placement, offset+row)
		if !ok || !line.header {
			return false
		}
		if m.expandedWidgets == nil {
			m.expandedWidgets = map[extensionUIKey]bool{}
		}
		if line.expanded {
			delete(m.expandedWidgets, line.key)
		} else {
			m.expandedWidgets[line.key] = true
		}
		m.clampExtensionWidgetScrollOffsets()
		m.resize()
		m.refreshViewport(false)
		return true
	}

	if maximum == 0 {
		return false
	}
	if m.widgetOffsets == nil {
		m.widgetOffsets = map[extensionWidgetOffsetKey]int{}
	}
	if event.Button == tea.MouseWheelUp {
		offset -= extensionWidgetScrollStep
	} else {
		offset += extensionWidgetScrollStep
	}
	nextOffset := max(0, min(offset, maximum))
	m.widgetOffsets[m.extensionWidgetOffsetKey(placement)] = nextOffset
	return true
}

func (m *model) rebuildExtensionWidgetOrder() {
	m.widgetOrder = make([]extensionUIKey, 0, len(m.extensionWidgets))
	for key := range m.extensionWidgets {
		m.widgetOrder = append(m.widgetOrder, key)
	}
	sort.Slice(m.widgetOrder, func(i, j int) bool { return extensionUIKeyLess(m.widgetOrder[i], m.widgetOrder[j]) })
}

func (m model) overlayExtensionSurfaces(lines []string) []string {
	width := m.contentWidth()
	for _, key := range m.extensionSurfaceOrder {
		surface, ok := m.extensionSurfaces[key]
		if !ok || !m.extensionUIKeyVisible(key) || surface.layout.width <= 0 || surface.layout.height <= 0 {
			continue
		}
		for row := 0; row < surface.layout.height; row++ {
			targetY := surface.layout.y + row
			if targetY < 0 || targetY >= len(lines) {
				continue
			}
			overlay := strings.Repeat(" ", surface.layout.width)
			if row < len(surface.frame.Lines) {
				overlay = renderExtensionFrameLine(surface.frame.Lines[row], surface.layout.width)
			}
			left := xansi.Cut(lines[targetY], 0, surface.layout.x)
			right := xansi.Cut(lines[targetY], surface.layout.x+surface.layout.width, width)
			lines[targetY] = padVisible(left+overlay+right, width)
		}
	}
	return lines
}

func renderExtensionFrameLine(line extensions.UIFrameLine, width int) string {
	return padVisible(xansi.Cut(renderExtensionFrameLineContent(line), 0, width), width)
}

func renderExtensionWidgetLine(line extensionWidgetLine, width int) string {
	if !line.header {
		return renderExtensionFrameLine(line.line, width)
	}
	chevron := "▸"
	if line.expanded {
		chevron = "▾"
	}
	suffix := renderPersistentStyle(mutedStyle, " "+chevron)
	contentWidth := max(0, width-lipgloss.Width(" "+chevron))
	content := xansi.Cut(renderExtensionFrameLineContent(line.line), 0, contentWidth)
	return padVisible(xansi.Cut(content+suffix, 0, width), width)
}

func renderExtensionFrameLineContent(line extensions.UIFrameLine) string {
	var rendered strings.Builder
	for _, span := range line.Spans {
		text := sanitizeExtensionUIText(span.Text)
		style := lipgloss.NewStyle().
			Bold(span.Style.Bold).
			Faint(span.Style.Dim).
			Italic(span.Style.Italic).
			Underline(span.Style.Underline).
			Strikethrough(span.Style.Strikethrough).
			Reverse(span.Style.Reverse)
		if color := normalizeExtensionUIColor(span.Style.Foreground); color != "" {
			style = style.Foreground(lipgloss.Color(color))
		}
		if color := normalizeExtensionUIColor(span.Style.Background); color != "" {
			style = style.Background(lipgloss.Color(color))
		}
		rendered.WriteString(style.Render(text))
	}
	return rendered.String()
}

func sanitizeExtensionUIText(text string) string {
	text = xansi.Strip(text)
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r':
			return ' '
		case '\t':
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
}

func sanitizeExtensionTranscriptText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	for index := range lines {
		lines[index] = sanitizeExtensionUIText(lines[index])
	}
	return strings.Join(lines, "\n")
}

func normalizeExtensionUIColor(color string) string {
	color = strings.TrimSpace(color)
	if len(color) != 7 || color[0] != '#' {
		return ""
	}
	for _, digit := range color[1:] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", digit) {
			return ""
		}
	}
	return color
}

func extensionMouseButton(button tea.MouseButton) string {
	switch button {
	case tea.MouseLeft:
		return "left"
	case tea.MouseMiddle:
		return "middle"
	case tea.MouseRight:
		return "right"
	case tea.MouseWheelUp:
		return "wheelUp"
	case tea.MouseWheelDown:
		return "wheelDown"
	case tea.MouseWheelLeft:
		return "wheelLeft"
	case tea.MouseWheelRight:
		return "wheelRight"
	default:
		return "none"
	}
}

func extensionMouseAction(msg tea.MouseMsg) string {
	switch mouseActionFor(msg) {
	case tuiMouseActionPress:
		return "press"
	case tuiMouseActionRelease:
		return "release"
	case tuiMouseActionMotion:
		return "motion"
	default:
		return "unknown"
	}
}

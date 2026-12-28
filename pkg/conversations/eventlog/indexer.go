package eventlog

import (
	"context"
	"sort"
	"time"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

const (
	// DefaultRefreshBudget bounds the indexing a query waits for.
	DefaultRefreshBudget = 500 * time.Millisecond
	// DefaultSweepInterval is how often the background loop catches up.
	DefaultSweepInterval = 30 * time.Second
)

// Source reads saved conversations. The conversation store implements it.
type Source interface {
	ConversationVersions(ctx context.Context) ([]convtypes.ConversationVersion, error)
	// LoadEventSource loads a conversation whose tool results hold only
	// their tool name, success and timestamp.
	LoadEventSource(ctx context.Context, id string) (convtypes.ConversationRecord, error)
	// LoadToolResults loads whole structured tool results by call ID.
	LoadToolResults(ctx context.Context, conversationID string, toolCallIDs []string) (map[string]tooltypes.StructuredToolResult, error)
}

// Indexer keeps the event log in step with saved conversations by comparing
// saved and indexed update times, without save-path hooks.
type Indexer struct {
	store         *Store
	source        Source
	refreshBudget time.Duration
	sweepInterval time.Duration

	// lock serializes indexing so a query refresh and the background loop
	// never write the same conversation concurrently. It is a channel so
	// waits can give up at a deadline or on cancellation.
	lock chan struct{}
	// loadFailures holds the version of each conversation that last failed
	// to load, so each failure is logged once. Guarded by lock.
	loadFailures map[string]time.Time
}

// errLoadFailed marks a conversation that could not be loaded. It stays
// pending, and later passes retry it.
var errLoadFailed = errors.New("failed to load the conversation")

// Option configures an Indexer.
type Option func(*Indexer)

// WithRefreshBudget sets how long Refresh may index before returning.
func WithRefreshBudget(budget time.Duration) Option {
	return func(indexer *Indexer) { indexer.refreshBudget = budget }
}

// WithSweepInterval sets the background loop's interval.
func WithSweepInterval(interval time.Duration) Option {
	return func(indexer *Indexer) { indexer.sweepInterval = interval }
}

// NewIndexer creates an indexer that projects source into store.
func NewIndexer(store *Store, source Source, options ...Option) *Indexer {
	indexer := &Indexer{
		store:         store,
		source:        source,
		refreshBudget: DefaultRefreshBudget,
		sweepInterval: DefaultSweepInterval,
		lock:          make(chan struct{}, 1),
		loadFailures:  make(map[string]time.Time),
	}
	for _, option := range options {
		option(indexer)
	}
	return indexer
}

// Store returns the event log the indexer writes.
func (i *Indexer) Store() *Store {
	return i.store
}

// Refresh indexes pending conversations, newest first, until its budget
// expires, and returns how many remain. Deleted conversations are pruned
// first, even while another pass holds the indexing lock, so queries do not
// see them. A conversation already being indexed finishes even if the budget
// expires.
func (i *Indexer) Refresh(ctx context.Context) (int, error) {
	result, err := i.sync(ctx, time.Now().Add(i.refreshBudget))
	return result.pending, err
}

// Run indexes in the background until ctx ends.
func (i *Indexer) Run(ctx context.Context) {
	ticker := time.NewTicker(i.sweepInterval)
	defer ticker.Stop()
	for first := true; ; first = false {
		start := time.Now()
		result, err := i.sync(ctx, time.Time{})
		log := logger.G(ctx)
		if err != nil && ctx.Err() == nil {
			log.WithError(err).Warn("failed to update the conversation event log; retrying on the next sweep")
		}
		if result.indexed > 0 {
			entry := log.WithField("count", result.indexed).WithField("duration", time.Since(start).Round(time.Millisecond))
			if first {
				entry.Info("projected conversations into the event log")
			} else {
				entry.Debug("projected conversations into the event log")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type syncResult struct {
	indexed int
	pending int
}

// sync makes one pass. A zero deadline means the pass is unbounded. Each
// conversation is attempted at most once per pass, so one that keeps
// changing cannot stall it.
func (i *Indexer) sync(ctx context.Context, deadline time.Time) (syncResult, error) {
	pending, err := i.pending(ctx)
	if err != nil {
		return syncResult{}, err
	}

	result := syncResult{pending: len(pending)}
	for _, version := range pending {
		if !i.acquire(ctx, deadline) {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			break
		}
		wrote, err := i.index(ctx, version)
		<-i.lock
		if errors.Is(err, errLoadFailed) {
			// Keep going, so one unreadable conversation cannot keep the
			// older ones behind it from ever being indexed.
			continue
		}
		if err != nil {
			return result, err
		}
		result.pending--
		if wrote {
			result.indexed++
		}
	}
	return result, nil
}

// pending removes the projections of deleted conversations, then lists
// conversations whose projection is missing or stale, newest first. It reads
// the projections before listing saved conversations, so it never removes
// one that another pass adds in between and needs no indexing lock. A
// conversation deleted while a pass indexes it is removed by the next pass.
func (i *Indexer) pending(ctx context.Context) ([]convtypes.ConversationVersion, error) {
	states, err := i.store.States(ctx)
	if err != nil {
		return nil, err
	}
	versions, err := i.source.ConversationVersions(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list saved conversations")
	}
	saved := make(map[string]struct{}, len(versions))
	var pending []convtypes.ConversationVersion
	for _, version := range versions {
		saved[version.ID] = struct{}{}
		if state, ok := states[version.ID]; !ok || !state.current(version) {
			pending = append(pending, version)
		}
	}
	var deleted []string
	for id := range states {
		if _, ok := saved[id]; !ok {
			deleted = append(deleted, id)
		}
	}
	if err := i.store.Delete(ctx, deleted); err != nil {
		return nil, err
	}
	sort.SliceStable(pending, func(a, b int) bool {
		return pending[a].UpdatedAt.After(pending[b].UpdatedAt)
	})
	return pending, nil
}

func (i *Indexer) acquire(ctx context.Context, deadline time.Time) bool {
	var expired <-chan time.Time
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case i.lock <- struct{}{}:
	case <-ctx.Done():
		return false
	case <-expired:
		return false
	}
	// The lock can be won as the deadline passes or ctx ends; do not start
	// work the caller has no time left for.
	if ctx.Err() != nil || (!deadline.IsZero() && !time.Now().Before(deadline)) {
		<-i.lock
		return false
	}
	return true
}

// index projects one conversation unless another pass already did. The
// caller must hold the indexing lock.
func (i *Indexer) index(ctx context.Context, version convtypes.ConversationVersion) (bool, error) {
	state, ok, err := i.store.State(ctx, version.ID)
	if err != nil {
		return false, err
	}
	if ok && state.current(version) {
		return false, nil
	}
	record, err := i.source.LoadEventSource(ctx, version.ID)
	if errors.Is(err, convtypes.ErrConversationNotFound) {
		return false, nil
	}
	if err != nil {
		return false, i.loadFailed(ctx, version, err)
	}
	document, err := BuildDocument(record)
	// Record the listed revision, so the next listing compares like with like.
	document.Source = version
	if err != nil {
		// Store the conversation without events and record the version, so
		// an unreadable transcript is retried only after it changes.
		logger.G(ctx).WithError(err).WithField("conversation_id", version.ID).
			Warn("projected only the metadata of a conversation whose transcript could not be read")
	}
	if err := i.serializeStructuredResults(ctx, &document); err != nil {
		return false, i.loadFailed(ctx, version, err)
	}
	delete(i.loadFailures, version.ID)
	if err := i.store.Replace(ctx, document); err != nil {
		return false, err
	}
	return true, nil
}

// loadFailed logs a conversation's load failure once per saved revision and
// returns errLoadFailed, or the context's error once it ends.
func (i *Indexer) loadFailed(ctx context.Context, version convtypes.ConversationVersion, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failed, ok := i.loadFailures[version.ID]; !ok || !failed.Equal(version.UpdatedAt) {
		i.loadFailures[version.ID] = version.UpdatedAt
		logger.G(ctx).WithError(err).WithField("conversation_id", version.ID).
			Warn("failed to load a conversation into the event log; retrying on later passes")
	}
	return errLoadFailed
}

// serializeStructuredResults fills the events whose content is a serialized
// structured tool result. BuildDocument serialized only the summaries the
// source loaded, so each is loaded whole; this is rare, as it applies only
// when the model's output was blank.
func (i *Indexer) serializeStructuredResults(ctx context.Context, document *Document) error {
	if len(document.structuredResults) == 0 {
		return nil
	}
	callIDs := make([]string, 0, len(document.structuredResults))
	for _, index := range document.structuredResults {
		callIDs = append(callIDs, document.Events[index].ToolCallID)
	}
	results, err := i.source.LoadToolResults(ctx, document.Conversation.ID, callIDs)
	if err != nil {
		return errors.Wrap(err, "failed to load structured tool results")
	}
	for _, index := range document.structuredResults {
		event := &document.Events[index]
		// As in the display transcript, a result that is missing or cannot
		// be serialized leaves the model's blank output.
		content := ""
		if result, ok := results[event.ToolCallID]; ok {
			if encoded, err := result.WithoutToolCards().MarshalJSON(); err == nil {
				content = string(encoded)
			}
		}
		event.Content = content
		event.ContentBytes = len(content)
	}
	document.structuredResults = nil
	return nil
}

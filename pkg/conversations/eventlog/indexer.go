package eventlog

import (
	"context"
	"sort"
	"time"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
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
	Load(ctx context.Context, id string) (convtypes.ConversationRecord, error)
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
}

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
// expires, and returns how many remain. Deleted conversations are always
// pruned first, so queries never see them. A conversation already being
// indexed finishes even if the budget expires.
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
	// Every write holds the lock, so listing and pruning under it cannot
	// remove a conversation another pass indexed after the listing.
	if !i.acquire(ctx, deadline) {
		if err := ctx.Err(); err != nil {
			return syncResult{}, err
		}
		pending, err := i.pending(ctx, false)
		return syncResult{pending: len(pending)}, err
	}
	pending, err := i.pending(ctx, true)
	<-i.lock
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

// pending lists conversations whose projection is missing or stale, newest
// first. With prune, it also removes projections of deleted conversations;
// the caller must then hold the indexing lock.
func (i *Indexer) pending(ctx context.Context, prune bool) ([]convtypes.ConversationVersion, error) {
	versions, err := i.source.ConversationVersions(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list saved conversations")
	}
	states, err := i.store.States(ctx)
	if err != nil {
		return nil, err
	}
	saved := make(map[string]struct{}, len(versions))
	var pending []convtypes.ConversationVersion
	for _, version := range versions {
		saved[version.ID] = struct{}{}
		if state, ok := states[version.ID]; !ok || !state.current(version) {
			pending = append(pending, version)
		}
	}
	if prune {
		var deleted []string
		for id := range states {
			if _, ok := saved[id]; !ok {
				deleted = append(deleted, id)
			}
		}
		if err := i.store.Delete(ctx, deleted); err != nil {
			return nil, err
		}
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
	record, err := i.source.Load(ctx, version.ID)
	if errors.Is(err, convtypes.ErrConversationNotFound) {
		return false, nil
	}
	if err != nil {
		return false, errors.Wrapf(err, "failed to load conversation %s", version.ID)
	}
	document, err := BuildDocument(record)
	if err != nil {
		// Store the conversation without events and record the version, so
		// an unreadable transcript is retried only after it changes.
		logger.G(ctx).WithError(err).WithField("conversation_id", version.ID).
			Warn("projected only the metadata of a conversation whose transcript could not be read")
	}
	if err := i.store.Replace(ctx, document); err != nil {
		return false, err
	}
	return true, nil
}

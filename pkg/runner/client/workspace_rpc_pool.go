package client

import (
	"context"
	"sync"
	"time"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"golang.org/x/sync/semaphore"
)

const (
	workspaceRPCProcesses = 16
	workspaceRPCQueue     = 8
	workspaceRPCIdle      = time.Minute
	workspaceRPCTimeout   = 30 * time.Second
)

// The connection generation owns the whole pool. No entry can survive a
// replacement connection, even if it registers with the same stable ID.
type workspaceRPCPool struct {
	ctx      context.Context
	cancel   context.CancelFunc
	runnerID string
	idle     time.Duration

	mu      sync.Mutex
	entries map[workspaceRPCKey]*workspaceRPCSlot
	slots   sync.WaitGroup // from insertion until the evicted host finishes closing
}

type workspaceRPCKey struct {
	user, roles, plugin, digest, extension string
	conversation, draft, cwd               string
	profile, environment                   string
	// Each worker still serializes calls to one process. All workers count
	// against the same global process budget and expire independently.
	version, worker int
}

type workspaceRPCSlot struct {
	key    workspaceRPCKey
	ctx    context.Context
	cancel context.CancelFunc

	// Protected by pool.mu. Users includes the owner and all waiters.
	users    int
	lastUsed time.Time
	timer    *time.Timer
	snapshot *extensions.WorkspaceExtension

	// Only the gate owner (or an evicted slot's finalizer) touches these.
	gate     *semaphore.Weighted
	instance ExecutionInstance
	rpc      *extensions.WorkspaceRPC
	startErr error
}

func newWorkspaceRPCPool(parent context.Context, runnerID string) *workspaceRPCPool {
	ctx, cancel := context.WithCancel(parent)
	return &workspaceRPCPool{
		ctx:      ctx,
		cancel:   cancel,
		runnerID: runnerID,
		idle:     workspaceRPCIdle,
		entries:  make(map[workspaceRPCKey]*workspaceRPCSlot),
	}
}

// reserve counts queued calls before waiting on the per-process gate. At
// capacity only an idle host can be displaced; never interrupt a live handler.
func (p *workspaceRPCPool) reserve(key workspaceRPCKey) (*workspaceRPCSlot, string) {
	p.mu.Lock()
	if p.ctx.Err() != nil {
		p.mu.Unlock()
		return nil, "stale_target"
	}
	slot := p.entries[key]
	if slot != nil && (slot.users >= 1+workspaceRPCQueue || slot.ctx.Err() != nil) {
		p.mu.Unlock()
		return nil, "busy"
	}
	var victim *workspaceRPCSlot
	if slot == nil && len(p.entries) >= workspaceRPCProcesses {
		for _, candidate := range p.entries {
			if candidate.users == 0 && (victim == nil || candidate.lastUsed.Before(victim.lastUsed)) {
				victim = candidate
			}
		}
		if victim == nil {
			p.mu.Unlock()
			return nil, "busy"
		}
		p.removeLocked(victim)
	}
	if slot == nil {
		ctx, cancel := context.WithCancel(p.ctx)
		slot = &workspaceRPCSlot{key: key, ctx: ctx, cancel: cancel, gate: semaphore.NewWeighted(1)}
		p.entries[key] = slot
		p.slots.Add(1)
	} else if slot.timer != nil {
		slot.timer.Stop()
		slot.timer = nil
	}
	slot.users++
	p.mu.Unlock()
	if victim != nil {
		p.dispose(victim)
	}
	return slot, ""
}

func (p *workspaceRPCPool) release(slot *workspaceRPCSlot) {
	p.mu.Lock()
	slot.users--
	if slot.users != 0 {
		p.mu.Unlock()
		return
	}
	if slot.ctx.Err() != nil || slot.rpc == nil {
		p.removeLocked(slot)
		p.mu.Unlock()
		p.dispose(slot)
		return
	}
	stamp := time.Now()
	slot.lastUsed = stamp
	slot.timer = time.AfterFunc(p.idle, func() {
		p.mu.Lock()
		if p.entries[slot.key] != slot || slot.users != 0 || slot.lastUsed != stamp {
			p.mu.Unlock()
			return
		}
		p.removeLocked(slot)
		p.mu.Unlock()
		p.dispose(slot)
	})
	p.mu.Unlock()
}

// Remove only idle slots. The caller must dispose of the slot outside p.mu.
func (p *workspaceRPCPool) removeLocked(slot *workspaceRPCSlot) {
	delete(p.entries, slot.key)
	slot.cancel()
	if slot.timer != nil {
		slot.timer.Stop()
	}
}

func (p *workspaceRPCPool) dispose(slot *workspaceRPCSlot) {
	slot.closeHost()
	p.slots.Done()
}

func (slot *workspaceRPCSlot) closeHost() {
	if slot.rpc != nil {
		slot.rpc.Close()
	}
	_ = closeExecutionResources(context.Background(), defaultCleanupTimeout, nil, slot.instance)
	slot.rpc, slot.instance = nil, nil
}

func (p *workspaceRPCPool) close(timeout time.Duration) error {
	if p == nil {
		return nil
	}
	// Revoke this connection immediately. A stalled filesystem or custom
	// loader must not prevent ordinary run cleanup or runner reconnection.
	p.cancel()
	return runBoundedCleanup(p.ctx, timeout, "workspace RPC pool", func(context.Context) error {
		p.mu.Lock()
		for _, slot := range p.entries {
			if slot.users == 0 {
				p.removeLocked(slot)
				go p.dispose(slot)
			}
		}
		p.mu.Unlock()
		// Cancellation drains waiters; the last user disposes of each busy slot.
		p.slots.Wait()
		return nil
	})
}

// Refresh only affected installations, independently of pinned agent runtimes.
// Do filesystem and configuration work without holding a service or pool lock.
func (s *Service) refreshWorkspaceRPC() {
	s.mu.Lock()
	p := s.workspaceRPC
	s.mu.Unlock()
	if p == nil {
		return
	}
	p.mu.Lock()
	checks := make(map[*workspaceRPCSlot]*extensions.WorkspaceExtension)
	for _, slot := range p.entries {
		if slot.snapshot != nil {
			checks[slot] = slot.snapshot
		}
	}
	p.mu.Unlock()
	for slot, previous := range checks {
		current, err := s.resolveWorkspaceExtension(slot.key)
		if err == nil && previous.Matches(current) {
			continue
		}
		p.mu.Lock()
		if p.entries[slot.key] != slot || slot.snapshot != previous {
			p.mu.Unlock()
			continue
		}
		slot.cancel()
		if slot.users != 0 {
			p.mu.Unlock()
			continue
		}
		p.removeLocked(slot)
		p.mu.Unlock()
		p.dispose(slot)
	}
}

package webplugins

import (
	"context"
	"crypto/rand"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"maps"
	"strconv"
	"sync"
	"time"

	"github.com/jingkaihe/kodelet/pkg/pluginrpc"
	"github.com/pkg/errors"
)

const (
	maxServiceMessage = pluginrpc.MaxBytes
	maxRunnerCalls    = 32
)

// ServiceRunner is bound to one authenticated service request. The second
// return value is a public runner error code, empty on success.
type ServiceRunner func(context.Context, string, json.RawMessage) (json.RawMessage, string)

// Call contains the browser's arguments and the daemon's verified identity.
type Call struct {
	Method  string
	Input   json.RawMessage
	Context CallContext
	Runner  ServiceRunner
}

// CallContext is supplied by the daemon, never decoded from browser input.
type CallContext struct {
	UserID    string   `json:"userId"`
	Roles     []string `json:"roles"`
	ProjectID string   `json:"projectId,omitempty"`
	Plugin    string   `json:"plugin"`
	Runner    bool     `json:"runner,omitzero"`
}

// RPCError is a service method error, not a transport or protocol failure.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }

// Services supervises the daemon's plugin services. Its zero value is ready to use.
type Services struct {
	HTTP map[string]HTTPService

	mu     sync.Mutex
	closed bool
	slots  map[string]*serviceSlot
}

// The gate serializes resolution, startup and RPCs for one plugin. Canceling
// the slot interrupts an active call without waiting to acquire the gate.
type serviceSlot struct {
	life   context.Context
	cancel context.CancelFunc
	gate   chan struct{}
	child  *serviceProcess
	users  int // active and queued callers, guarded by Services.mu
}

func (s *Services) reserve(name string) (*serviceSlot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("web plugin services are closed")
	}
	if s.slots == nil {
		s.slots = make(map[string]*serviceSlot)
	}
	slot := s.slots[name]
	if slot == nil {
		life, cancel := context.WithCancel(context.Background())
		slot = &serviceSlot{life: life, cancel: cancel, gate: make(chan struct{}, 1)}
		s.slots[name] = slot
	}
	slot.users++
	return slot, nil
}

func (s *Services) release(name string, slot *serviceSlot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot.users--
	// No caller can change child with zero users. Do not retain uninstalled
	// names, failed starts or idle HTTP slots.
	if slot.users == 0 && slot.child == nil && s.slots[name] == slot {
		delete(s.slots, name)
		slot.cancel()
	}
}

// Stop interrupts calls and reaps the current child. Future calls resolve
// the installation afresh, including when the same version is reinstalled.
func (s *Services) Stop(name string) {
	s.mu.Lock()
	slot := s.slots[name]
	s.mu.Unlock()
	if slot != nil {
		s.stop(name, slot)
	}
}

func (s *Services) stop(name string, slot *serviceSlot) {
	slot.cancel()
	slot.gate <- struct{}{}
	if slot.child != nil {
		slot.child.stop()
	}
	<-slot.gate
	s.mu.Lock()
	if s.slots[name] == slot {
		delete(s.slots, name)
	}
	s.mu.Unlock()
}

// Close permanently prevents new calls and waits for all children to exit.
func (s *Services) Close() {
	s.mu.Lock()
	s.closed = true
	slots := maps.Clone(s.slots)
	s.mu.Unlock()
	for _, slot := range slots {
		slot.cancel()
	}
	for name, slot := range slots {
		s.stop(name, slot)
	}
}

// Call never retries a service method or any of its runner calls. Even a
// failed exchange may have committed changes.
func (s *Services) Call(ctx context.Context, store *Store, name, digest string, call Call) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	slot, err := s.reserve(name)
	if err != nil {
		return nil, err
	}
	defer s.release(name, slot)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-slot.life.Done():
		return nil, slot.life.Err()
	case slot.gate <- struct{}{}:
	}
	defer func() { <-slot.gate }()
	detach := context.AfterFunc(slot.life, cancel)
	defer detach()
	if err := slot.life.Err(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Never use a resolution obtained before queuing behind another call.
	config, script, dir, err := store.ResolveService(name, digest)
	if err != nil {
		return nil, err
	}
	id := rand.Text()
	call.Context.Plugin = name
	request, err := serviceRequest(id, call)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p := slot.child; p != nil && (p.digest != digest || p.exited.Load() || config.Transport != "stdio") {
		p.stop()
		slot.child = nil
	}
	var exchange func(context.Context, []byte) ([]byte, error)
	switch config.Transport {
	case "stdio":
		if slot.child == nil {
			slot.child, err = startService(config, name, digest, script, dir)
			if err != nil {
				return nil, err
			}
		}
		exchange = slot.child.exchange
	case "http":
		exchange = s.HTTP[name].call
	default:
		return nil, errors.New("unsupported web plugin service transport")
	}
	result, err := exchangeService(ctx, exchange, id, request, call.Runner)
	var methodErr *RPCError
	if err != nil && slot.child != nil && !errors.As(err, &methodErr) {
		slot.child.stop()
		slot.child = nil
	}
	return result, err
}

func serviceRequest(id string, call Call) ([]byte, error) {
	const tooLarge = InvalidError("web plugin service request exceeds 1 MiB")
	call.Context.Runner = call.Runner != nil
	if len(call.Input) == 0 {
		call.Input = json.RawMessage(`{}`)
	}
	if len(call.Input) > maxServiceMessage {
		return nil, tooLarge
	}
	request, err := jsonv2.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  call.Method,
		"params":  map[string]any{"input": call.Input, "context": call.Context},
	})
	if err != nil {
		return nil, InvalidError("invalid web plugin service request")
	}
	if len(request) > maxServiceMessage {
		return nil, tooLarge
	}
	return request, nil
}

// A service either finishes the original call or asks for one runner result.
// Keep the same gate, transport, deadline and caller throughout the dialogue.
func exchangeService(ctx context.Context, exchange func(context.Context, []byte) ([]byte, error), id string, request []byte, runner ServiceRunner) (json.RawMessage, error) {
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := exchange(ctx, request)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		var reply serviceReply
		if err := jsonv2.Unmarshal(data, &reply, jsonv2.RejectUnknownMembers(runner != nil)); err != nil || reply.Version != "2.0" {
			return nil, errors.New("invalid web plugin service response")
		}
		if reply.ID == id {
			return reply.result()
		}
		// The unpredictable parent ID also fences late stdio frames from
		// earlier callers of this same long-lived process.
		call := reply.Call
		if runner == nil || n > maxRunnerCalls || reply.ID != id+":"+strconv.Itoa(n) ||
			call == nil || call.Method != "rpc.runner.call" || reply.Result != nil || reply.Error != nil ||
			!pluginrpc.ValidMethod(call.Params.Method) || call.Params.Input == nil {
			return nil, errors.New("invalid web plugin service runner request")
		}
		result, code := runner(ctx, call.Params.Method, call.Params.Input)
		request, err = runnerResponse(reply.ID, result, code)
		if err != nil {
			return nil, err
		}
	}
}

type serviceReply struct {
	Version string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
	Call    *struct {
		Method string `json:"method"`
		Params struct {
			Method string          `json:"method"`
			Input  json.RawMessage `json:"input"`
		} `json:"params"`
	} `json:",embed"`
}

func runnerResponse(id string, result json.RawMessage, code string) ([]byte, error) {
	if code == "" {
		data, err := jsonv2.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		if err != nil || len(data) <= maxServiceMessage {
			return data, err
		}
		code = "too_large"
	}
	return jsonv2.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "error": RPCError{Code: -32000, Message: code},
	})
}

func (reply serviceReply) result() (json.RawMessage, error) {
	// An explicit null is a result, not an absent member.
	if reply.Call != nil || (reply.Result == nil) == (reply.Error == nil) {
		return nil, errors.New("invalid web plugin service response")
	}
	if reply.Result != nil {
		return reply.Result, nil
	}
	var failure struct {
		Code    *int    `json:"code"`
		Message *string `json:"message"`
	}
	if err := jsonv2.Unmarshal(reply.Error, &failure); err != nil || failure.Code == nil || failure.Message == nil {
		return nil, errors.New("invalid web plugin service error")
	}
	return nil, &RPCError{Code: *failure.Code, Message: *failure.Message}
}

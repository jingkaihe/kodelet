package client

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

// The extension launcher currently executes only on the runner host. Do not
// interpret a virtual provider's directory as a path on that host.
func (s *Service) supportsWorkspaceRPC() bool {
	provider, ok := s.instanceProvider.(*DirectWorkspaceInstanceProvider)
	return ok && provider != nil
}

func (s *Service) workspaceExtensionCall(ctx context.Context, raw json.RawMessage) protocol.WorkspaceExtensionCallResult {
	ctx, cancel := context.WithTimeout(ctx, workspaceRPCTimeout)
	defer cancel()
	if len(raw) > protocol.WorkspaceRPCMaxBytes {
		return protocol.WorkspaceExtensionCallResult{Error: "too_large"}
	}
	var params protocol.WorkspaceExtensionCallParams
	if err := jsonv2.Unmarshal(raw, &params, jsonv2.RejectUnknownMembers(true)); err != nil ||
		(params.ConversationID == "") == (params.DraftID == "") ||
		params.Plugin == "" || params.Digest == "" || params.Extension == "" ||
		params.Method == "" || params.Version <= 0 || len(params.Input) == 0 {
		return protocol.WorkspaceExtensionCallResult{Error: "invalid_input"}
	}
	if strings.TrimSpace(params.UserID) == "" ||
		(!slices.Contains(params.Roles, "terminal") && !slices.Contains(params.Roles, "admin")) {
		return protocol.WorkspaceExtensionCallResult{Error: "forbidden"}
	}
	if !s.supportsWorkspaceRPC() {
		return protocol.WorkspaceExtensionCallResult{Error: "incompatible"}
	}
	s.mu.Lock()
	pool := s.workspaceRPC
	s.mu.Unlock()
	if pool == nil {
		return protocol.WorkspaceExtensionCallResult{Error: "stale_target"}
	}
	cwd, err := s.instanceProvider.ResolveWorkingDirectory(ctx, params.CWD)
	if ctx.Err() != nil {
		return workspaceRPCFailure(ctx.Err())
	}
	if err != nil || cwd == "" {
		return protocol.WorkspaceExtensionCallResult{Error: "stale_target"}
	}
	roles, _ := json.Marshal(params.Roles)
	key := workspaceRPCKey{
		user: params.UserID, roles: string(roles), plugin: params.Plugin, digest: params.Digest,
		extension: params.Extension, version: params.Version,
		conversation: params.ConversationID, draft: params.DraftID, cwd: cwd,
		profile: params.Profile, environment: params.EnvironmentProfile,
	}
	slot, failure := pool.reserve(key)
	if failure != "" {
		return protocol.WorkspaceExtensionCallResult{Error: failure}
	}
	defer pool.release(slot)
	stop := context.AfterFunc(slot.ctx, cancel)
	defer stop()
	if err := slot.gate.Acquire(ctx, 1); err != nil {
		return workspaceRPCFailure(err)
	}
	defer slot.gate.Release(1)
	if slot.ctx.Err() != nil {
		return protocol.WorkspaceExtensionCallResult{Error: "stale_target"}
	}
	// A queued caller's original path (including any symlinks) must still
	// select this slot, even when reusing an already initialized companion.
	currentCWD, err := s.instanceProvider.ResolveWorkingDirectory(ctx, params.CWD)
	if ctx.Err() != nil {
		return workspaceRPCFailure(ctx.Err())
	}
	if err != nil || currentCWD != key.cwd {
		return protocol.WorkspaceExtensionCallResult{Error: "stale_target"}
	}
	if err := s.prepareWorkspaceRPC(ctx, pool, slot, params.Roles); err != nil {
		slot.close()
		return workspaceRPCFailure(err)
	}
	result, err := slot.rpc.Call(ctx, params.Method, params.Version, params.Input)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		if !errors.Is(err, extensions.RPCInvalidInput) {
			slot.close()
		}
		return workspaceRPCFailure(err)
	}
	if slot.ctx.Err() != nil {
		return protocol.WorkspaceExtensionCallResult{Error: "stale_target"}
	}
	return protocol.WorkspaceExtensionCallResult{Result: result}
}

func workspaceRPCFailure(err error) protocol.WorkspaceExtensionCallResult {
	var safe extensions.WorkspaceRPCError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return protocol.WorkspaceExtensionCallResult{Error: "timeout"}
	case errors.Is(err, context.Canceled):
		return protocol.WorkspaceExtensionCallResult{Error: "cancelled"}
	case errors.As(err, &safe):
		return protocol.WorkspaceExtensionCallResult{Error: string(safe)}
	default:
		return protocol.WorkspaceExtensionCallResult{Error: "failed"}
	}
}

func (s *Service) resolveWorkspaceExtension(key workspaceRPCKey) (*extensions.WorkspaceExtension, error) {
	host, err := s.loadConfig("", key.profile, key.environment)
	if err != nil {
		return nil, extensions.RPCForbidden
	}
	trusted, err := extensions.LoadConfigFromSettings(host.ExtensionSettings)
	if err != nil {
		return nil, extensions.RPCForbidden
	}
	var workspace llmtypes.Config
	if s.profileConfigLoader == nil && s.workspaceConfigLoader == nil {
		// Legacy single-profile loaders (including global Viper) cannot
		// establish configuration provenance. Retain the policy ceiling but
		// pass no configuration, and still honor repository restrictions.
		trusted.Config = nil
		loader, err := NewWorkspaceConfigLoader(map[string]any{"extensions": host.ExtensionSettings}, nil)
		if err != nil {
			return nil, extensions.RPCForbidden
		}
		workspace, err = loader(key.cwd, "")
		if err != nil {
			return nil, extensions.RPCForbidden
		}
	} else {
		workspace, err = s.loadConfig(key.cwd, key.profile, key.environment)
		if err != nil {
			return nil, extensions.RPCForbidden
		}
	}
	effective, err := extensions.LoadConfigFromSettings(workspace.ExtensionSettings)
	if err != nil {
		return nil, extensions.RPCForbidden
	}
	return extensions.ResolveWorkspaceExtension(key.extension, key.cwd, trusted, effective)
}

// Called under the slot's gate, including after a wait. An executable or policy
// change retires the old generation before the first dispatch to the new one.
func (s *Service) prepareWorkspaceRPC(ctx context.Context, pool *workspaceRPCPool, slot *workspaceRPCSlot, roles []string) error {
	if slot.startErr != nil {
		return slot.startErr
	}
	current, err := s.resolveWorkspaceExtension(slot.key)
	if err != nil {
		return err
	}
	if slot.rpc != nil && slot.rpc.Alive() && current.Matches(slot.snapshot) {
		return nil
	}
	slot.close()
	if err := ctx.Err(); err != nil {
		return err
	}
	key := slot.key
	slot.instance, err = s.instanceProvider.Create(ctx, ExecutionInstanceSpec{
		ConversationID: key.conversation,
		CWD:            key.cwd,
	})
	if err != nil || slot.instance == nil || slot.instance.WorkingDirectory() != key.cwd {
		return extensions.RPCUnavailable
	}
	pool.mu.Lock()
	slot.snapshot = current
	pool.mu.Unlock()
	slot.rpc, err = current.Start(ctx, extensions.WorkspaceRPCContext{
		RunnerID:       pool.runnerID,
		ConversationID: key.conversation,
		UserID:         key.user,
		Roles:          roles,
		Plugin:         key.plugin,
	})
	if err != nil {
		if ctx.Err() == nil {
			// All calls waiting for this startup share its failure. The last
			// waiter removes the failed slot; a later explicit call may retry.
			slot.startErr = err
		}
		return err
	}
	// Initialization can block. Never dispatch if approval changed during it.
	verified, err := s.resolveWorkspaceExtension(key)
	if err != nil {
		return err
	}
	if !current.Matches(verified) {
		return extensions.RPCUnavailable
	}
	return nil
}

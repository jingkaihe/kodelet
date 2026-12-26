package registry

import (
	"context"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/pkg/errors"
)

type artifactToolRegistration struct {
	name   string
	ctx    context.Context
	cancel context.CancelFunc
}

// ActiveTool is the server-owned identity of a tool call that is still running.
type ActiveTool struct {
	Context        context.Context
	Name           string
	ConversationID string
	Project        *protocol.ProjectGrant
}

func (r *Registry) registerArtifactTool(ctx context.Context, params runnerpayload.ToolExecuteParams) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := modelHelperKey{strings.TrimSpace(params.RunID), strings.TrimSpace(params.ToolCallID)}
	if key.runID == "" || key.toolCallID == "" {
		return nil, errors.New("tool run and call IDs are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.activeRunLinkLocked(key.runID, false); err != nil {
		return nil, err
	}
	if r.runs[key.runID].Status != RunStatusRunning {
		return nil, errors.New("artifact access requires a running tool owner")
	}
	if r.runs[key.runID].codeChildren[key.toolCallID] != nil {
		return nil, errors.New("tool call ID was already used by a code child")
	}
	if r.artifactTools == nil {
		r.artifactTools = make(map[modelHelperKey]*artifactToolRegistration)
	}
	if _, exists := r.artifactTools[key]; exists {
		return nil, errors.New("tool call is already active")
	}
	ctx, cancel := context.WithCancel(ctx)
	registration := &artifactToolRegistration{name: params.Name, ctx: ctx, cancel: cancel}
	r.artifactTools[key] = registration
	return func() {
		cancel()
		r.mu.Lock()
		if r.artifactTools[key] == registration {
			delete(r.artifactTools, key)
		}
		r.mu.Unlock()
	}, nil
}

// ActiveTool authorizes a runner's request against the tool call it belongs to
// and that runner's connection generation.
func (r *Registry) ActiveTool(identity UIRequestIdentity, runID, toolCallID string) (ActiveTool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run := r.runs[runID]
	owner := r.artifactTools[modelHelperKey{runID, toolCallID}]
	runner, err := r.currentRunnerLocked(identity.RunnerID, identity.ConnectionID, identity.Generation)
	if err != nil ||
		run == nil ||
		owner == nil ||
		owner.ctx.Err() != nil ||
		run.Status != RunStatusRunning ||
		run.RunnerID != identity.RunnerID ||
		run.connectionID != identity.ConnectionID ||
		run.generation != identity.Generation ||
		!runnerHasActiveRun(runner, runID) {
		return ActiveTool{}, errors.New("the request requires active tool and runner ownership")
	}
	return ActiveTool{
		Context:        owner.ctx,
		Name:           owner.name,
		ConversationID: run.ConversationID,
		Project:        run.project,
	}, nil
}

// ArtifactToolContext authorizes artifact operations against an active tool,
// returning server-owned conversation identity.
func (r *Registry) ArtifactToolContext(identity UIRequestIdentity, runID, toolCallID string) (context.Context, string, error) {
	tool, err := r.ActiveTool(identity, runID, toolCallID)
	return tool.Context, tool.ConversationID, err
}

func (r *Registry) clearRunArtifactToolsLocked(runID string) {
	for key, registration := range r.artifactTools {
		if key.runID == runID {
			registration.cancel()
			delete(r.artifactTools, key)
		}
	}
}

package agentenv

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// ReloadResourcesToolName is a host-owned, model-only control tool.
const ReloadResourcesToolName = "reload_resources"

// ResourcesReloadedDisplay labels a completed reload in user-facing transcripts.
const ResourcesReloadedDisplay = "Resources reloaded"

// ReloadOutcome reports a between-turn reload to the model and to the user.
type ReloadOutcome struct {
	// Reloaded is false when the previous environment was kept.
	Reloaded bool
	// Message is the model-facing notice.
	Message string
	// Display is the user-facing transcript marker text.
	Display string
}

// reloadResourcesDescription tells the model when a reload helps, not how it works.
const reloadResourcesDescription = `Reload this run's Kodelet resources after the current tool batch: extensions and their tools, skills, recipes, AGENTS.md and other context files, kodelet-config.yaml, and the top-level extensions, skills and context settings in the runner's Kodelet config. Model settings, profiles, runner settings and server settings are not reloaded. If extensions.enabled or skills.enabled was false when Kodelet started, setting it to true has no effect until Kodelet restarts. Ask the user to restart Kodelet if any of these must change.

Call it once after editing these resources, rebuilding compiled extensions first. Ordinary file changes don't need it.

Your next turn starts with a message reporting the outcome. If reload is refused, the existing resources stay active. If an extension fails to start, fix the reported error and reload again.`

// reloadResourcesTool queues a reload that the provider loop performs between turns.
type reloadResourcesTool struct {
	*remoteToolProxy
	environment *RemoteEnvironment
}

func newReloadResourcesTool(environment *RemoteEnvironment) *reloadResourcesTool {
	return &reloadResourcesTool{
		environment: environment,
		remoteToolProxy: newRemoteToolProxy(runnerpayload.ToolDefinition{
			Name:        ReloadResourcesToolName,
			Description: reloadResourcesDescription,
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			ModelOnly:   true,
		}),
	}
}

// Available reports whether the runner can replace its resources during a run.
func (t *reloadResourcesTool) Available() bool {
	t.environment.mu.RLock()
	defer t.environment.mu.RUnlock()
	return t.environment.wireManifest.Capabilities.EnvironmentReload
}

func (*reloadResourcesTool) ValidateInput(_ tooltypes.State, parameters string) error {
	var input map[string]json.RawMessage
	if json.Unmarshal([]byte(parameters), &input) != nil || input == nil || len(input) != 0 {
		return errors.New("reload_resources expects an empty object")
	}
	return nil
}

func (*reloadResourcesTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{
		Result: "Reload requested. The current tool batch will finish before resources are replaced; the next message will report the outcome.",
	}
}

// Commit queues the reload once the old environment's hooks have accepted the
// call. It must never wait for the reload from inside a tool batch.
func (t *reloadResourcesTool) Commit(ctx context.Context) error {
	e := t.environment
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !e.opened || e.closing || e.reloading || e.reloadFailed {
		return errors.New("remote environment cannot queue a reload")
	}
	e.reloadPending = true
	return nil
}

// HasPendingReload reports a request awaiting the next between-turn checkpoint.
func (e *RemoteEnvironment) HasPendingReload() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.opened && !e.closing && e.reloadPending
}

// ReloadPendingResources replaces only this run's snapshot. A refusal leaves
// the old environment usable; every uncertain/destructive failure is fatal.
// The provider calls this only after all tool results and turn.end hooks finish.
func (e *RemoteEnvironment) ReloadPendingResources(ctx context.Context) (outcome ReloadOutcome, err error) {
	e.mu.Lock()
	if !e.reloadPending {
		e.mu.Unlock()
		return ReloadOutcome{}, nil
	}
	if !e.opened || e.closing || e.reloading || e.reloadFailed {
		e.mu.Unlock()
		return ReloadOutcome{}, errors.New("remote environment cannot reload")
	}
	e.reloadPending = false
	e.reloading = true
	params := protocol.RunReloadParams{RunID: e.runID, ExpectedEnvironmentRevision: e.wireManifest.EnvironmentRevision}
	config := e.hostConfig.Clone()
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.reloading = false
		e.reloadFailed = err != nil
		e.mu.Unlock()
	}()
	if err := ctx.Err(); err != nil {
		return ReloadOutcome{}, err
	}
	result, err := e.controller.ReloadRun(ctx, params)
	if err != nil {
		return ReloadOutcome{}, errors.Wrap(err, "resource reload failed; the run cannot safely continue")
	}
	if err := ctx.Err(); err != nil {
		return ReloadOutcome{}, err
	}
	if result.Refusal != "" {
		refusal := "Resource reload refused: " + result.Refusal
		return ReloadOutcome{Message: refusal, Display: refusal}, nil
	}
	manifest, err := e.convertManifest(result.Manifest, config)
	if err != nil {
		return ReloadOutcome{}, errors.Wrap(err, "invalid reloaded environment")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return ReloadOutcome{}, err
	}
	if !e.opened || e.closing || e.runID != params.RunID {
		return ReloadOutcome{}, errors.New("run stopped while reloading resources")
	}
	e.manifest = manifest
	e.wireManifest = result.Manifest
	e.turnTools = nil
	outcome = ReloadOutcome{
		Reloaded: true,
		Message:  "Workspace resources reloaded. Use the refreshed tools, schemas and context for the rest of this run.",
		Display:  ResourcesReloadedDisplay,
	}
	if warning := strings.TrimSpace(result.Warning); warning != "" {
		outcome.Message = "Workspace resources reloaded, but some extensions failed to start and are unavailable:\n" + warning +
			"\nFix them and call reload_resources again to load them. Use the refreshed tools, schemas and context for the rest of this run."
		outcome.Display = "Resources reloaded; some extensions failed to start"
	}
	return outcome, nil
}

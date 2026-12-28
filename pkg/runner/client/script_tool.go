package client

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/codemode"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

// executeScriptTool runs one tool for a script in the daemon. It is the same
// call a script on this runner would make, except that the reply is sent back.
func (s *Service) executeScriptTool(ctx context.Context, run *activeRun, params runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error) {
	if !run.openParams.ScriptToolCalls {
		return runnerpayload.ToolExecuteResult{}, errors.New("this run did not negotiate script tool calls")
	}
	if !scriptCallable(run.manifest.Tools, params.Name) {
		return blockedScriptTool(params, "tool is not available to scripts"), nil
	}
	var updates agentenv.ToolUpdateSink
	if params.WantUpdates {
		var err error
		if updates, err = toolUpdateSink(ctx, s.currentPeer(), run, params); err != nil {
			return runnerpayload.ToolExecuteResult{}, err
		}
		merged := &mergedUpdates{send: updates, interval: scriptUpdateInterval}
		defer merged.stop()
		updates = merged.add
	}
	execution, err := s.executeRunTool(tools.ContextWithScriptCall(ctx), run, params, true, updates)
	if err != nil {
		return execution, err
	}
	return scriptToolResult(params, execution), nil
}

func scriptCallable(definitions []runnerpayload.ToolDefinition, name string) bool {
	for _, definition := range definitions {
		if definition.Name == name {
			return name != "code_execute" && !definition.ModelOnly
		}
	}
	return false
}

func blockedScriptTool(params runnerpayload.ToolExecuteParams, reason string) runnerpayload.ToolExecuteResult {
	result := tooltypes.BlockedToolResult{ToolName: params.Name, Reason: reason, Outcome: tooltypes.OutcomeBlocked}
	return runnerpayload.ToolExecuteResult{
		Result: runnerpayload.ToolResult{Structured: result.StructuredData()},
		Script: &runnerpayload.ScriptReply{FailureKind: "blocked", FailureOutcome: "not_started", FailureMessage: reason},
	}
}

// scriptToolResult separates what the script reads from what the UI shows, and
// keeps both within one runner message.
func scriptToolResult(params runnerpayload.ToolExecuteParams, execution runnerpayload.ToolExecuteResult) runnerpayload.ToolExecuteResult {
	reply := codeReply(execution)
	wire := &runnerpayload.ScriptReply{Text: reply.Text, Truncated: reply.Truncated, Attachments: reply.Attachments}
	encoded, encodeErr := json.Marshal(reply)
	if encodeErr == nil && reply.Data != nil {
		wire.Data, encodeErr = json.Marshal(reply.Data)
	}
	var failure *tools.CodeToolError
	if errors.As(tools.CodeToolFailure(params.Name, params.ToolCallID, execution.FailureKind, execution.FailureOutcome, reply), &failure) {
		wire.FailureKind, wire.FailureOutcome, wire.FailureMessage = failure.Kind, failure.Outcome, failure.Message
	}
	if encodeErr != nil || len(encoded) > codemode.MaxHostResponseBytes {
		outcome := "completed"
		if wire.FailureOutcome != "" {
			outcome = wire.FailureOutcome
		}
		wire = &runnerpayload.ScriptReply{
			FailureKind:    "invalid_output",
			FailureOutcome: outcome,
			FailureMessage: tools.CodeReplyLimitMessage,
		}
	}

	display := *reply.Result
	display.Data, display.Attachments = nil, nil
	if body, err := json.Marshal(display); err != nil || len(body)+len(reply.Input) > tools.MaxCodeDetailBytes {
		display.Metadata, reply.Input = nil, nil
		wire.DetailsOmitted = true
	} else if text, ok := tools.CodeDetailText(display); ok && text != "" && text == wire.Text {
		wire.Text, wire.TextInDetails = "", true
	}
	return runnerpayload.ToolExecuteResult{
		Input:    reply.Input,
		Result:   runnerpayload.ToolResult{Structured: display},
		Modified: execution.Modified,
		Metrics:  execution.Metrics,
		Script:   wire,
	}
}

const scriptUpdateInterval = 100 * time.Millisecond

// mergedUpdates sends the latest partial output at most once per interval, and
// nothing for a call that ends sooner. Each update repeats the whole output, so
// sending every one would cost far more than the result.
type mergedUpdates struct {
	send     agentenv.ToolUpdateSink
	interval time.Duration

	mu      sync.Mutex
	latest  *agentenv.ToolUpdate
	pending *time.Timer
	stopped bool
	sending sync.Mutex // Keeps updates in order while a slow link holds one up.
}

func (m *mergedUpdates) add(update agentenv.ToolUpdate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return
	}
	m.latest = &update
	if m.pending == nil {
		m.pending = time.AfterFunc(m.interval, m.flush)
	}
}

func (m *mergedUpdates) flush() {
	m.sending.Lock()
	defer m.sending.Unlock()
	m.mu.Lock()
	update := m.latest
	m.latest, m.pending = nil, nil
	if m.stopped {
		update = nil
	}
	m.mu.Unlock()
	if update != nil {
		m.send(*update)
	}
}

func (m *mergedUpdates) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = true
	if m.pending != nil {
		m.pending.Stop()
	}
}

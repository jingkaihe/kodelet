package client

import (
	"context"
	"encoding/json"

	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

func contextWithRunnerProjectCaller(ctx context.Context, peer Peer, run *activeRun, toolCallID string) context.Context {
	var caller tooltypes.ProjectCaller
	if peer != nil && run.openParams.Project != nil {
		caller = func(ctx context.Context, input json.RawMessage) (tooltypes.ProjectReply, error) {
			var reply tooltypes.ProjectReply
			err := peer.Call(ctx, runnerpayload.MethodProjectCall, runnerpayload.ProjectCallParams{
				RunID: run.id, ToolCallID: toolCallID, Input: input,
			}, &reply)
			return reply, err
		}
	}
	return tooltypes.ContextWithProjectCaller(ctx, caller)
}

package client

import (
	"context"
	"encoding/json"

	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

func contextWithRunnerProjectCaller(ctx context.Context, peer Peer, run *activeRun, toolCallID string) context.Context {
	var caller tooltypes.ProjectCaller
	if peer != nil && run.openParams.Project != nil {
		caller = func(ctx context.Context, input json.RawMessage) (tooltypes.ProjectReply, error) {
			var reply tooltypes.ProjectReply
			err := peer.Call(ctx, runnerpayload.MethodProjectCall, runnerpayload.ProjectCallParams{
				RunID: run.id, ToolCallID: toolCallID, Input: input,
			}, &reply)
			var refused *protocol.RPCError
			if err != nil && !errors.As(err, &refused) {
				err = errors.Wrap(err, "the daemon did not answer, so a change may or may not be saved; read it again before you retry")
			}
			return reply, err
		}
	}
	return tooltypes.ContextWithProjectCaller(ctx, caller)
}

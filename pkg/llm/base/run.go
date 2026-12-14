package base

import (
	"context"

	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/sysprompt"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

// ModelAndTokens chooses the main or weak model and its output budget.
func (t *Thread) ModelAndTokens(opt llmtypes.MessageOpt) (string, int) {
	if !opt.UseWeakModel || t.Config.WeakModel == "" {
		return t.Config.Model, t.Config.MaxTokens
	}
	limit := t.Config.WeakModelMaxTokens
	if limit <= 0 {
		limit = t.Config.MaxTokens
	}
	return t.Config.WeakModel, limit
}

type runThread interface {
	llmtypes.Thread
	HasPendingSteer(context.Context) bool
}

// AgentRun owns one SendMessage lifecycle. Providers retain control of history,
// compaction, wire requests and cleanup of partially completed exchanges.
type AgentRun struct {
	thread     runThread
	handler    llmtypes.MessageHandler
	opt        llmtypes.MessageOpt
	reason     llmtypes.AgentRunReason
	stoppedErr error
}

// OpenRun pins the environment before processing the incoming message.
func OpenRun(ctx context.Context, thread runThread, handler llmtypes.MessageHandler, opt llmtypes.MessageOpt) (*AgentRun, error) {
	if _, err := OpenEnvironment(ctx, thread); err != nil {
		return nil, errors.Wrap(err, "failed to open agent environment")
	}
	return &AgentRun{thread: thread, handler: handler, opt: opt}, nil
}

// Close reports cancellations even when SendMessage returns the last complete
// answer. An environment close failure must not mask a provider error.
func (r *AgentRun) Close(ctx context.Context, err error) error {
	runErr := err
	if runErr == nil {
		runErr = r.stoppedErr
	}
	if runErr == nil {
		runErr = ctx.Err()
	}
	outcome := llmtypes.NewAgentRunOutcome(runErr, r.reason)
	if closeErr := CloseEnvironmentWithOutcome(context.WithoutCancel(ctx), r.thread, outcome); err == nil && closeErr != nil {
		return errors.Wrap(closeErr, "failed to close agent environment")
	}
	return err
}

// Turns dispatches hooks around each exchange, including its tool results.
// A follow-up must be checkpointed before another request can consume it.
func (r *AgentRun) Turns(
	ctx context.Context,
	model string,
	exchange func(systemPrompt string, opt llmtypes.MessageOpt) (output string, toolsUsed bool, err error),
) (string, error) {
	if err := DispatchAgentStart(ctx, r.thread); err != nil {
		return "", errors.Wrap(err, "failed to dispatch agent start")
	}
	var finalOutput string
	maxTurns := max(r.opt.MaxTurns, 0)
	for completed := 0; ; completed++ {
		if ctx.Err() != nil {
			logger.G(ctx).Info("stopping kodelet.llm." + r.thread.Provider())
			break
		}
		if err := HandlePendingEnvironmentReload(ctx, r.thread, r.handler, r.opt.NoSaveConversation); err != nil {
			return "", err
		}
		if maxTurns > 0 && completed >= maxTurns {
			r.reason = llmtypes.AgentRunReasonTurnLimit
			logger.G(ctx).WithField("turn_count", completed).
				WithField("max_turns", maxTurns).
				Warn("reached maximum turn limit, stopping interaction")
			break
		}
		turn := completed + 1
		if err := DispatchTurnStart(ctx, r.thread, turn); err != nil {
			return "", errors.Wrap(err, "failed to dispatch turn start")
		}
		// Reloads can change both configuration and the environment between turns.
		contexts := EnvironmentContexts(r.thread)
		prompt := sysprompt.SystemPrompt(model, r.thread.GetConfig(), contexts)
		prompt, err := ProcessSystemPrompt(ctx, r.thread, prompt)
		if err != nil {
			return "", errors.Wrap(err, "failed to process agent initialization")
		}

		output, toolsUsed, err := exchange(prompt, r.opt.WithTurnInitiator(completed))
		if errors.Is(err, context.Canceled) {
			r.stoppedErr = err
			break
		}
		if err != nil {
			return "", err
		}
		finalOutput = output

		// Both hooks still observe the final turn when no follow-up budget remains.
		canContinue := maxTurns == 0 || turn < maxTurns
		followUp, err := TriggerTurnEnd(ctx, r.thread, r.handler, output, turn, canContinue)
		hook := "turn end"
		if err == nil && !followUp && !toolsUsed {
			hook = "agent end"
			followUp, err = HandleAgentStopFollowUps(ctx, r.thread, r.handler, canContinue)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				r.stoppedErr = err
				break
			}
			return "", errors.Wrap(err, "failed to dispatch "+hook)
		}
		if followUp {
			if !r.opt.NoSaveConversation {
				if err := r.thread.SaveConversation(context.WithoutCancel(ctx)); err != nil {
					return "", errors.Wrap(err, "failed to checkpoint extension follow-ups")
				}
			}
			continue
		}
		if toolsUsed || (canContinue && r.thread.HasPendingSteer(ctx)) {
			continue
		}
		break
	}
	return finalOutput, nil
}

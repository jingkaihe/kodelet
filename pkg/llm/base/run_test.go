package base

import (
	"context"
	"testing"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type runEnvironment struct {
	recordingAgentEnvironment
	outcome  llmtypes.AgentRunOutcome
	closeErr error
}

func (e *runEnvironment) CloseWithOutcome(_ context.Context, outcome llmtypes.AgentRunOutcome) error {
	e.outcome = outcome
	return e.closeErr
}

type runStub struct {
	*environmentThreadStub
	saves   int
	saveErr error
}

func (s *runStub) SaveConversation(context.Context) error {
	s.saves++
	return s.saveErr
}

func (*runStub) HasPendingSteer(context.Context) bool { return false }

func TestAgentRun(t *testing.T) {
	failure := errors.New("dispatch failed")
	for _, tt := range []struct {
		name                 string
		env                  recordingAgentEnvironment
		exchangeErr, saveErr error
		toolsUsed            bool
		wantReason           llmtypes.AgentRunReason
		wantErr              string
	}{
		{name: "agent start", env: recordingAgentEnvironment{agentStartErr: failure}, wantErr: "failed to dispatch agent start"},
		{name: "turn start", env: recordingAgentEnvironment{turnStartErr: failure}, wantErr: "failed to dispatch turn start"},
		{name: "agent init", env: recordingAgentEnvironment{agentInitErr: failure}, wantErr: "failed to process agent initialization"},
		{name: "turn end", env: recordingAgentEnvironment{turnEndErr: failure}, wantErr: "failed to dispatch turn end"},
		{name: "agent end", env: recordingAgentEnvironment{agentEndErr: failure}, wantErr: "failed to dispatch agent end"},
		{name: "provider failure", exchangeErr: failure, wantErr: "dispatch failed"},
		{name: "canceled exchange", exchangeErr: context.Canceled, wantReason: llmtypes.AgentRunReasonCanceled},
		{
			name:       "end hook deadline",
			env:        recordingAgentEnvironment{agentEndErr: context.DeadlineExceeded},
			wantReason: llmtypes.AgentRunReasonDeadlineExceeded,
		},
		{
			name:    "canceled checkpoint is not a graceful stop",
			env:     recordingAgentEnvironment{followUps: []string{"again"}},
			saveErr: context.Canceled,
			wantErr: "failed to checkpoint extension follow-ups",
		},
		{name: "tools exhaust the budget", toolsUsed: true, wantReason: llmtypes.AgentRunReasonTurnLimit},
		{
			name:       "end hook observes the last turn without appending",
			env:        recordingAgentEnvironment{followUps: []string{"again"}},
			wantReason: llmtypes.AgentRunReasonCompleted,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env := &runEnvironment{recordingAgentEnvironment: tt.env, closeErr: errors.New("close failed")}
			thread := &runStub{
				environmentThreadStub: &environmentThreadStub{threadStub: &threadStub{}, environment: env},
				saveErr:               tt.saveErr,
			}
			run, err := OpenRun(t.Context(), thread, &recordingHandler{}, llmtypes.MessageOpt{MaxTurns: 2})
			require.NoError(t, err)
			var initiators []string
			output, err := run.Turns(t.Context(), "test", func(_ string, opt llmtypes.MessageOpt) (string, bool, error) {
				initiators = append(initiators, opt.Initiator)
				return "answer", tt.toolsUsed, tt.exchangeErr
			})
			closed := run.Close(t.Context(), err)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.ErrorIs(t, closed, err, "a close failure must not mask the original error")
				assert.Empty(t, output)
				assert.LessOrEqual(t, len(initiators), 1)
				return
			}
			require.NoError(t, err)
			assert.ErrorIs(t, closed, env.closeErr)
			assert.Equal(t, tt.wantReason, env.outcome.Reason)
			if tt.exchangeErr != nil {
				assert.Empty(t, output)
				return
			}
			assert.Equal(t, "answer", output)
			if tt.env.agentEndErr != nil {
				require.Len(t, initiators, 1)
				return
			}
			assert.Equal(t, []string{llmtypes.InitiatorUser, llmtypes.InitiatorAgent}, initiators)
			assert.Equal(t, []int{1, 2}, env.turnStartCalls)
			if tt.toolsUsed {
				assert.Zero(t, env.agentEndCalls)
				return
			}
			assert.Equal(t, 2, env.agentEndCalls)
			assert.Equal(t, []string{"again"}, thread.userMessages)
			assert.Equal(t, 1, thread.saves)
		})
	}
}

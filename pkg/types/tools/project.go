package tools

import (
	"context"
	"encoding/json"

	"github.com/pkg/errors"
)

// ProjectReply is the daemon's answer to one project tool call. A refused
// request has an error, with details such as the current state of an item.
type ProjectReply struct {
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Details json.RawMessage `json:"details,omitempty"`
}

// ProjectRefusedError reports a request that the daemon refused, with details
// that help to correct it.
type ProjectRefusedError struct {
	Message string
	Details json.RawMessage
}

func (e *ProjectRefusedError) Error() string { return e.Message }

// ProjectCaller sends a project tool's input to the daemon, which holds the
// project. The daemon takes the tool and project from the active tool call.
type ProjectCaller func(ctx context.Context, input json.RawMessage) (ProjectReply, error)

type projectCallerContextKey struct{}

// ContextWithProjectCaller installs the capability for one tool operation.
func ContextWithProjectCaller(ctx context.Context, caller ProjectCaller) context.Context {
	return context.WithValue(ctx, projectCallerContextKey{}, caller)
}

// CallProject returns the daemon's answer, or a ProjectRefusedError. It fails
// closed when the tool's host installed no capability.
func CallProject(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
	caller, _ := ctx.Value(projectCallerContextKey{}).(ProjectCaller)
	if caller == nil {
		return nil, errors.New("project tools need a conversation in a project")
	}
	reply, err := caller(ctx, input)
	if err == nil && reply.Error != "" {
		err = &ProjectRefusedError{Message: reply.Error, Details: reply.Details}
	}
	return reply.Result, err
}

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

// ProjectCaller sends a project tool's input to the daemon, which holds the
// project. The daemon takes the tool and project from the active tool call.
type ProjectCaller func(ctx context.Context, input json.RawMessage) (ProjectReply, error)

type projectCallerContextKey struct{}

// ContextWithProjectCaller installs the capability for one tool operation.
func ContextWithProjectCaller(ctx context.Context, caller ProjectCaller) context.Context {
	return context.WithValue(ctx, projectCallerContextKey{}, caller)
}

// CallProject fails closed when the tool's host installed no capability.
func CallProject(ctx context.Context, input json.RawMessage) (ProjectReply, error) {
	caller, _ := ctx.Value(projectCallerContextKey{}).(ProjectCaller)
	if caller == nil {
		return ProjectReply{}, errors.New("project tools need a conversation in a project")
	}
	return caller(ctx, input)
}

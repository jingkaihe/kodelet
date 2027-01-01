package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/pluginrpc"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
)

const maxWebPluginCallBytes = pluginrpc.MaxBytes

type webPluginCall struct {
	Method    string                 `json:"method"`
	Params    json.RawMessage        `json:"params"`
	ProjectID string                 `json:"projectId"`
	Target    *webPluginRunnerTarget `json:"target"`
}

// Identity and project access come from the daemon, never the RPC payload.
func (s *Server) handleWebPluginRPC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	principal, ok := principalFromContext(r.Context())
	if !s.webPluginServicesAllowed() || !ok || principal.ID == "" {
		s.writeErrorResponse(w, http.StatusForbidden, "web plugin services are disabled", nil)
		return
	}
	if len(r.Header.Values("Origin")) != 0 && !requestOriginMatches(r) {
		s.writeErrorResponse(w, http.StatusForbidden, "plugin calls require the same origin", nil)
		return
	}
	if !s.requireWebPluginJSON(w, r) {
		return
	}
	var request webPluginCall
	if !s.readWebPluginJSON(w, r, &request, maxWebPluginCallBytes, "invalid plugin call", "plugin call exceeds 1 MiB") {
		return
	}
	if !pluginrpc.ValidMethod(request.Method) {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid plugin method", nil)
		return
	}
	vars := mux.Vars(r)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	caller := webplugins.CallContext{UserID: principal.ID, Roles: principal.Roles}
	if request.ProjectID != "" {
		project, err := s.projects.Get(ctx, request.ProjectID)
		if err != nil {
			s.writeProjectError(w, err)
			return
		}
		caller.ProjectID = project.ID
	}
	name, digest := vars["name"], vars["digest"]
	call := webplugins.Call{Method: request.Method, Input: request.Params, Context: caller}
	var workspace *workspaceRunnerTarget
	if target := request.Target; target != nil {
		if !principal.HasRole(RoleTerminal) {
			s.writeRunnerRPCError(w, "forbidden")
			return
		}
		query := target.query()
		if query == nil {
			s.writeRunnerRPCError(w, "invalid_input")
			return
		}
		manifest, release, err := s.webPlugins.BeginRunnerService(name, digest, cancel)
		if err != nil {
			s.writeRunnerRPCError(w, "forbidden")
			return
		}
		defer release()
		if !s.requireWebPluginAccess(w, manifest) {
			return
		}
		var code string
		workspace, code = s.resolvePluginWorkspace(ctx, *target, query)
		if code != "" {
			s.writeRunnerRPCError(w, code)
			return
		}
		call.Runner = s.serviceRunner(manifest, digest, principal, *target, workspace)
	}
	result, err := s.webPluginServices.Call(ctx, &s.webPlugins, name, digest, call)
	if err != nil {
		s.writeWebPluginRPCError(w, err)
		return
	}
	if workspace != nil {
		if code := s.checkServiceWorkspace(ctx, *request.Target, workspace); code != "" {
			s.writeRunnerRPCError(w, code)
			return
		}
	}
	s.writeJSONResponse(w, map[string]json.RawMessage{"result": result})
}

func (s *Server) serviceRunner(manifest webplugins.Manifest, digest string, principal Principal, target webPluginRunnerTarget, pinned *workspaceRunnerTarget) webplugins.ServiceRunner {
	base := runnerCallParams(manifest, digest, principal, target, pinned)
	return func(ctx context.Context, worker int, method string, input json.RawMessage) (json.RawMessage, string) {
		if !manifest.RunnerRPC.Allows(method) {
			return nil, "forbidden"
		}
		if code := s.checkServiceWorkspace(ctx, target, pinned); code != "" {
			return nil, code
		}
		params := base
		if pinned.Runner.WorkspaceRPCWorkers {
			params.Worker = worker
		}
		params.Method, params.Input = method, input
		result, code := s.callWorkspaceExtension(ctx, target, params)
		if code != "" {
			public, _, _ := runnerRPCFailure(code)
			return nil, public
		}
		if code := s.checkServiceWorkspace(ctx, target, pinned); code != "" {
			return nil, code
		}
		return result, ""
	}
}

// A service can run across a reconnect, draft promotion or change of policy.
// Resolve afresh, but never retarget the original call or its final result.
func (s *Server) checkServiceWorkspace(ctx context.Context, t webPluginRunnerTarget, pinned *workspaceRunnerTarget) string {
	current, code := s.resolvePluginWorkspace(ctx, t, t.query())
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	if ctx.Err() != nil {
		return "cancelled"
	}
	if code != "" || current.CWD != pinned.CWD || current.Profile != pinned.Profile ||
		current.ExtensionProfile != pinned.ExtensionProfile || current.EnvironmentProfile != pinned.EnvironmentProfile {
		return "stale_target"
	}
	return ""
}

func (s *Server) writeWebPluginRPCError(w http.ResponseWriter, err error) {
	var rpc *webplugins.RPCError
	var invalid webplugins.InvalidError
	switch {
	case errors.As(err, &invalid):
		s.writeErrorResponse(w, http.StatusBadRequest, invalid.Error(), nil)
	case errors.Is(err, webplugins.ErrNotFound):
		s.writeErrorResponse(w, http.StatusNotFound, "plugin service unavailable; reload to check for changes", nil)
	case errors.Is(err, context.DeadlineExceeded):
		s.writeErrorResponse(w, http.StatusGatewayTimeout, "plugin service timed out", nil)
	case errors.Is(err, context.Canceled):
		s.writeErrorResponse(w, http.StatusServiceUnavailable, "plugin call cancelled", nil)
	case errors.As(err, &rpc):
		// Only explicit, public application errors may carry service text.
		status := map[int]int{
			-32601: http.StatusNotFound,
			-32602: http.StatusBadRequest,
			-32003: http.StatusForbidden,
			-32009: http.StatusConflict,
		}[rpc.Code]
		if status != 0 {
			s.writeErrorResponse(w, status, rpc.Message, nil)
		} else {
			s.writeErrorResponse(w, http.StatusBadGateway, "plugin service failed", nil)
		}
	default:
		s.writeErrorResponse(w, http.StatusBadGateway, "could not reach the plugin service", err)
	}
}

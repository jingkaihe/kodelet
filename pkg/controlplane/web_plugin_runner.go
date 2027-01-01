package controlplane

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/pluginrpc"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
)

type webPluginRunnerCall struct {
	Target webPluginRunnerTarget `json:"target"`
	Method string                `json:"method"`
	Input  jsontext.Value        `json:"input"`
}

// JSON v2 allocates an embedded pointer when any of its fields is present.
// This rejects even null or empty draft overrides on a saved conversation.
type webPluginRunnerTarget struct {
	Kind       string `json:"kind"`
	RunnerID   string `json:"runnerId"`
	Generation int64  `json:"generation"`
	Saved      *struct {
		ConversationID string `json:"conversationId"`
	} `json:",embed"`
	Draft *struct {
		DraftID            string  `json:"draftId"`
		CWD                string  `json:"cwd"`
		Profile            string  `json:"profile"`
		EnvironmentProfile *string `json:"environmentProfile"`
	} `json:",embed"`
}

// Only the validated target, never the request query, can select the workspace.
func (t webPluginRunnerTarget) query() url.Values {
	if t.Generation < 1 || t.RunnerID == "" || strings.TrimSpace(t.RunnerID) != t.RunnerID {
		return nil
	}
	q := url.Values{"runnerId": {t.RunnerID}}
	switch {
	case t.Kind == "saved" && t.Saved != nil && t.Draft == nil && validReceiptID(t.Saved.ConversationID):
		q.Set("conversationId", t.Saved.ConversationID)
	case t.Kind == "draft" && t.Draft != nil && t.Saved == nil && validReceiptID(t.Draft.DraftID):
		q.Set("conversationId", t.Draft.DraftID)
		q.Set("cwd", t.Draft.CWD)
		q.Set("profile", t.Draft.Profile)
		if t.Draft.EnvironmentProfile != nil {
			q.Set("environmentProfile", *t.Draft.EnvironmentProfile)
		}
	default:
		return nil
	}
	return q
}

func (s *Server) handleWebPluginRunnerRPC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	principal, ok := principalFromContext(r.Context())
	if !ok || principal.ID == "" || s.config.resolvedWebAuthMode() == WebAuthModeNone ||
		(len(r.Header.Values("Origin")) != 0 && !requestOriginMatches(r)) {
		s.writeRunnerRPCError(w, "forbidden")
		return
	}
	if !s.requireWebPluginJSON(w, r) {
		return
	}
	var call webPluginRunnerCall
	if err := decodeWebPluginJSON(w, r, &call, maxWebPluginCallBytes); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeRunnerRPCError(w, "too_large")
		} else {
			s.writeRunnerRPCError(w, "invalid_input")
		}
		return
	}
	query := call.Target.query()
	if query == nil || len(call.Input) == 0 || !pluginrpc.ValidMethod(call.Method) {
		s.writeRunnerRPCError(w, "invalid_input")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	vars := mux.Vars(r)
	manifest, release, err := s.webPlugins.BeginRunnerCall(vars["name"], vars["digest"], call.Method, cancel)
	if err != nil {
		s.writeRunnerRPCError(w, "forbidden")
		return
	}
	defer release()
	if !s.requireWebPluginAccess(w, manifest) {
		return
	}

	workspace, code := s.resolvePluginWorkspace(ctx, call.Target, query)
	if code != "" {
		s.writeRunnerRPCError(w, code)
		return
	}
	params := runnerCallParams(manifest, vars["digest"], principal, call.Target, workspace)
	params.Method, params.Input = call.Method, []byte(call.Input)
	result, code := s.callWorkspaceExtension(ctx, call.Target, params)
	if code != "" {
		s.writeRunnerRPCError(w, code)
		return
	}
	payload, err := json.Marshal(protocol.WorkspaceExtensionCallResult{Result: result})
	if err != nil {
		s.writeRunnerRPCError(w, "failed")
		return
	}
	if len(payload) > maxWebPluginCallBytes {
		s.writeRunnerRPCError(w, "too_large")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(payload)
}

func (s *Server) resolvePluginWorkspace(ctx context.Context, t webPluginRunnerTarget, query url.Values) (*workspaceRunnerTarget, string) {
	if s.runnerRegistry == nil || s.conversationService == nil {
		return nil, "offline"
	}
	runner, found := s.runnerRegistry.Runner(t.RunnerID)
	if !found || !runner.Connected {
		return nil, "offline"
	}
	if runner.Generation != t.Generation {
		return nil, "stale_target"
	}
	if !runner.WorkspaceRPC {
		return nil, "unsupported"
	}
	// Registration exposes a connected generation before its initial manifest
	// probe and heartbeat. Match the workspace picker, including active turns.
	if runner.Status != runnerregistry.RunnerStatusIdle && runner.Status != runnerregistry.RunnerStatusBusy {
		return nil, "not_ready"
	}
	var target *workspaceRunnerTarget
	var resolveErr *workspaceRunnerTargetError
	if t.Kind == "saved" {
		target, resolveErr = s.resolveWorkspaceRunnerTarget(ctx, query)
	} else {
		var saved bool
		target, saved, resolveErr = s.resolveConversationWorkspaceTargetWithPolicy(ctx, query, true)
		if saved {
			return nil, "stale_target"
		}
	}
	if resolveErr != nil || target.Runner.ID != t.RunnerID || target.Runner.Generation != t.Generation {
		return nil, "stale_target"
	}
	return target, ""
}

func runnerCallParams(manifest webplugins.Manifest, digest string, principal Principal, t webPluginRunnerTarget, workspace *workspaceRunnerTarget) protocol.WorkspaceExtensionCallParams {
	params := protocol.WorkspaceExtensionCallParams{
		Plugin: manifest.Name, Digest: digest, Extension: manifest.RunnerRPC.Extension,
		Version: manifest.RunnerRPC.Version, UserID: principal.ID, Roles: principal.Roles,
		CWD: workspace.CWD, Profile: workspace.Profile, EnvironmentProfile: workspace.EnvironmentProfile,
	}
	if t.Kind == "saved" {
		params.ConversationID = t.Saved.ConversationID
	} else {
		params.DraftID = t.Draft.DraftID
	}
	return params
}

func (s *Server) callWorkspaceExtension(ctx context.Context, t webPluginRunnerTarget, params protocol.WorkspaceExtensionCallParams) (result []byte, code string) {
	start := time.Now()
	defer func() {
		if ctx.Err() != nil {
			result, code = nil, "cancelled"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				code = "timeout"
			}
		}
		outcome := code
		if outcome == "" {
			outcome = "ok"
		}
		logger.G(ctx).WithField("plugin", params.Plugin).WithField("digest", params.Digest).
			WithField("method", params.Method).WithField("runner_id", t.RunnerID).
			WithField("duration", time.Since(start)).WithField("outcome", outcome).Debug("web plugin runner RPC")
	}()
	// The peer bounds the encoded request, including its JSON-RPC envelope.
	var reply protocol.WorkspaceExtensionCallResult
	err := s.runnerRegistry.CallRunner(ctx, t.RunnerID, t.Generation, protocol.MethodWorkspaceExtensionCall, params, &reply)
	switch {
	case errors.Is(err, runnerregistry.ErrRunnerCapabilityUnsupported):
		return nil, "unsupported"
	case errors.Is(err, context.DeadlineExceeded):
		return nil, "timeout"
	case err != nil:
		current, found := s.runnerRegistry.Runner(t.RunnerID)
		if !found || !current.Connected {
			return nil, "offline"
		}
		if current.Generation != t.Generation {
			return nil, "stale_target"
		}
		return nil, "failed"
	case reply.Error != "":
		// Never return or log an arbitrary diagnostic supplied by a runner.
		switch reply.Error {
		case "invalid_input", "forbidden", "stale_target", "unavailable", "incompatible", "busy", "too_large", "timeout", "cancelled":
			return nil, reply.Error
		default:
			return nil, "failed"
		}
	case len(reply.Result) == 0:
		return nil, "failed"
	}
	return reply.Result, ""
}

func (s *Server) writeRunnerRPCError(w http.ResponseWriter, code string) {
	code, status, message := runnerRPCFailure(code)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	s.writeJSONResponse(w, map[string]string{"error": message, "code": code})
}

func runnerRPCFailure(code string) (string, int, string) {
	status, message := http.StatusBadGateway, "runner extension call failed"
	switch code {
	case "invalid_input":
		status, message = http.StatusBadRequest, "invalid runner call or input"
	case "forbidden":
		status, message = http.StatusForbidden, "runner call not permitted; check permissions or reload the plugin"
	case "stale_target":
		status, message = http.StatusConflict, "workspace changed; reselect the workspace"
	case "offline":
		code, status, message = "unavailable", http.StatusServiceUnavailable, "runner unavailable; reconnect the runner"
	case "not_ready":
		code, status, message = "unavailable", http.StatusServiceUnavailable, "runner not ready; check its status and try again"
	case "unavailable":
		status, message = http.StatusServiceUnavailable, "companion unavailable; install the extension globally on the selected runner"
	case "unsupported":
		code, status, message = "incompatible", http.StatusNotImplemented, "runner does not support workspace RPC; upgrade the runner"
	case "incompatible":
		status, message = http.StatusConflict, "extension method or version mismatch; update the plugin and companion together"
	case "busy":
		status, message = http.StatusTooManyRequests, "runner extension is busy"
	case "too_large":
		status, message = http.StatusRequestEntityTooLarge, "runner request or response exceeds 1 MiB"
	case "timeout":
		status, message = http.StatusGatewayTimeout, "runner call timed out"
	case "cancelled":
		status, message = http.StatusServiceUnavailable, "runner call cancelled"
	default:
		code = "failed"
	}
	return code, status, message
}

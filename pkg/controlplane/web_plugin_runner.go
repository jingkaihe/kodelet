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
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
)

// The tagged target has two distinct sets of fields. Even an empty directory
// or profile override on a saved conversation is a malformed request.
type webPluginRunnerTarget struct {
	Kind       string `json:"kind"`
	RunnerID   string `json:"runnerId"`
	Generation int64  `json:"generation"`
}

type webPluginRunnerCall struct {
	Target jsontext.Value `json:"target"`
	Method string         `json:"method"`
	Input  jsontext.Value `json:"input"`
}

func (t *webPluginRunnerTarget) parse(data jsontext.Value) (url.Values, bool) {
	if json.Unmarshal(data, t) != nil || t.Generation < 1 || t.RunnerID == "" || strings.TrimSpace(t.RunnerID) != t.RunnerID {
		return nil, false
	}
	q := url.Values{"runnerId": {t.RunnerID}}
	switch t.Kind {
	case "saved":
		var saved struct {
			webPluginRunnerTarget
			ConversationID string `json:"conversationId"`
		}
		if json.Unmarshal(data, &saved, json.RejectUnknownMembers(true)) != nil || !validReceiptID(saved.ConversationID) {
			return nil, false
		}
		q.Set("conversationId", saved.ConversationID)
	case "draft":
		var draft struct {
			webPluginRunnerTarget
			DraftID            string  `json:"draftId"`
			CWD                string  `json:"cwd"`
			Profile            string  `json:"profile"`
			EnvironmentProfile *string `json:"environmentProfile"`
		}
		if json.Unmarshal(data, &draft, json.RejectUnknownMembers(true)) != nil || !validReceiptID(draft.DraftID) {
			return nil, false
		}
		q.Set("conversationId", draft.DraftID)
		q.Set("cwd", draft.CWD)
		q.Set("profile", draft.Profile)
		if draft.EnvironmentProfile != nil {
			q.Set("environmentProfile", *draft.EnvironmentProfile)
		}
	default:
		return nil, false
	}
	return q, true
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
	var target webPluginRunnerTarget
	query, ok := target.parse(call.Target)
	if !ok || len(call.Input) == 0 || !webplugins.ValidMethod(call.Method) {
		s.writeRunnerRPCError(w, "invalid_input")
		return
	}
	start := time.Now()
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

	// Resolve with only the validated target, never query-string overrides.
	check := r.Clone(ctx)
	check.URL.RawQuery = query.Encode()
	params := protocol.WorkspaceExtensionCallParams{
		Plugin: manifest.Name, Digest: vars["digest"], Extension: manifest.RunnerRPC.Extension,
		Version: manifest.RunnerRPC.Version, Method: call.Method, Input: []byte(call.Input),
		UserID: principal.ID, Roles: principal.Roles,
	}
	payload, code := s.callWorkspaceExtension(check, target, params)
	if ctx.Err() != nil {
		code = "cancelled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = "timeout"
		}
	}
	logger.G(ctx).WithField("plugin", manifest.Name).WithField("digest", params.Digest).
		WithField("method", call.Method).WithField("runner_id", target.RunnerID).
		WithField("duration", time.Since(start)).WithField("outcome", code).Debug("web plugin runner RPC")
	if code != "ok" {
		s.writeRunnerRPCError(w, code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(payload)
}

func (s *Server) callWorkspaceExtension(r *http.Request, t webPluginRunnerTarget, params protocol.WorkspaceExtensionCallParams) ([]byte, string) {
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
		params.ConversationID = r.URL.Query().Get("conversationId")
		target, resolveErr = s.resolveWorkspaceRunnerTarget(r)
	} else {
		params.DraftID = r.URL.Query().Get("conversationId")
		var saved bool
		target, saved, resolveErr = s.resolveConversationWorkspaceTargetWithPolicy(r, true)
		if saved {
			return nil, "stale_target"
		}
	}
	if resolveErr != nil || target.Runner.ID != t.RunnerID || target.Runner.Generation != t.Generation {
		return nil, "stale_target"
	}
	params.CWD, params.Profile, params.EnvironmentProfile = target.CWD, target.Profile, target.EnvironmentProfile
	request, err := json.Marshal(params)
	if err != nil {
		return nil, "invalid_input"
	}
	if len(request) > maxWebPluginCallBytes {
		return nil, "too_large"
	}
	var reply protocol.WorkspaceExtensionCallResult
	err = s.runnerRegistry.CallRunner(r.Context(), t.RunnerID, t.Generation, protocol.MethodWorkspaceExtensionCall, params, &reply)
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
	case len(reply.Result) > maxWebPluginCallBytes:
		return nil, "too_large"
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		return nil, "failed"
	}
	if len(payload) > maxWebPluginCallBytes {
		return nil, "too_large"
	}
	return payload, "ok"
}

func (s *Server) writeRunnerRPCError(w http.ResponseWriter, code string) {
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
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	s.writeJSONResponse(w, map[string]string{"error": message, "code": code})
}

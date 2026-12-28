package controlplane

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"mime"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
)

// Service code runs as the daemon user. Installing page code alone, or
// accessing an unauthenticated development server, must not opt the host in.
func (s *Server) webPluginServicesAllowed() bool {
	return os.Getenv("KODELET_ALLOW_WEB_PLUGIN_SERVICES") == "1" && s.config.resolvedWebAuthMode() != WebAuthModeNone
}

// The middleware has already verified this credential and required RoleAdmin.
func serviceInstallAuthorized(r *http.Request) bool {
	authorization, ok := explicitAuthorizationHeader(r)
	scheme, token, _ := strings.Cut(authorization, " ")
	return ok && strings.EqualFold(scheme, "Bearer") && token != "" && len(r.Header.Values("Origin")) == 0
}

const maxWebPluginCallBytes = 1 << 20

var pluginMethodName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,127}$`)

type webPluginCall struct {
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	ProjectID string          `json:"projectId"`
}

// Only the method and its input cross from the browser. The daemon supplies
// caller identity, checks project access just like GET /projects/{id}, and
// selects a pinned service. No incoming HTTP headers or cookies are relayed.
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
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		s.writeErrorResponse(w, http.StatusUnsupportedMediaType, "expected application/json", nil)
		return
	}
	var request webPluginCall
	body := http.MaxBytesReader(w, r.Body, maxWebPluginCallBytes)
	if err := jsonv2.UnmarshalRead(body, &request, jsonv2.RejectUnknownMembers(true)); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeErrorResponse(w, http.StatusRequestEntityTooLarge, "plugin call exceeds 1 MiB", nil)
		} else {
			s.writeErrorResponse(w, http.StatusBadRequest, "invalid plugin call", nil)
		}
		return
	}
	if !pluginMethodName.MatchString(request.Method) || strings.HasPrefix(request.Method, "rpc.") {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid plugin method", nil)
		return
	}
	if request.Params == nil {
		request.Params = json.RawMessage(`{}`)
	}
	vars := mux.Vars(r)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	caller := webplugins.CallContext{UserID: principal.ID, Roles: principal.Roles, Plugin: vars["name"]}
	if request.ProjectID != "" {
		project, err := s.projects.Get(ctx, request.ProjectID)
		if err != nil {
			s.writeProjectError(w, err)
			return
		}
		caller.ProjectID = project.ID
	}
	result, err := s.webPluginServices.Call(ctx, &s.webPlugins, vars["name"], vars["digest"], webplugins.Call{
		Method: request.Method, Input: request.Params, Context: caller,
	})
	if err != nil {
		s.writeWebPluginRPCError(w, err)
		return
	}
	s.writeJSONResponse(w, map[string]json.RawMessage{"result": result})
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

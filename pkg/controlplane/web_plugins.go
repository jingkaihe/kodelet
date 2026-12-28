package controlplane

import (
	"encoding/json/v2"
	"mime"
	"net/http"
	"os"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
)

// Includes base64 expansion of two 4 MiB bundles and the JSON envelope.
const maxWebPluginRequestBytes = 12 << 20

// Never publish service commands or arguments to the signed-in page.
type webPluginDescriptor struct {
	Name       string `json:"name"`
	APIVersion int    `json:"apiVersion"`
	Digest     string `json:"digest"`
	Service    bool   `json:"service,omitempty"`
}

func (s *Server) setupWebPluginRoutes(api *mux.Router) {
	api.HandleFunc("/web-plugins", s.requireRole(RoleUser, s.listWebPlugins(false))).Methods("GET")
	api.HandleFunc("/web-plugins/{name}/{digest}.js", s.requireRole(RoleUser, s.handleWebPluginBundle)).Methods("GET")
	api.HandleFunc("/web-plugins/{name}/{digest}/rpc", s.requireRole(RoleUser, s.handleWebPluginRPC)).Methods("POST")
	api.HandleFunc("/admin/web-plugins", s.requireRole(RoleAdmin, s.listWebPlugins(true))).Methods("GET")
	api.HandleFunc("/admin/web-plugins", s.requireRole(RoleAdmin, s.handleWebPluginChange)).Methods("POST")
	api.HandleFunc("/admin/web-plugins/{name}/disable", s.requireRole(RoleAdmin, s.handleWebPluginChange)).Methods("POST")
}

func (s *Server) listWebPlugins(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "private, no-cache, no-store")
		installed, err := s.webPlugins.List()
		if err != nil {
			s.writeWebPluginError(w, err)
			return
		}
		if admin {
			s.writeJSONResponse(w, map[string]any{"plugins": installed})
			return
		}
		active := []webPluginDescriptor{}
		for _, p := range installed {
			if p.Enabled && (p.Service == nil || s.webPluginServicesAllowed()) {
				active = append(active, webPluginDescriptor{
					Name: p.Name, APIVersion: p.APIVersion, Digest: p.Digest, Service: p.Service != nil,
				})
			}
		}
		s.writeJSONResponse(w, map[string]any{"plugins": active})
	}
}

func (s *Server) handleWebPluginBundle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	vars := mux.Vars(r)
	data, err := s.webPlugins.Bundle(vars["name"], vars["digest"])
	if err != nil {
		s.writeWebPluginError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/javascript")
	_, _ = w.Write(data)
}

func (s *Server) handleWebPluginChange(w http.ResponseWriter, r *http.Request) {
	// Prevent cross-origin HTML forms from submitting administrative changes.
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		s.writeErrorResponse(w, http.StatusUnsupportedMediaType, "expected application/json", nil)
		return
	}
	var plugin webplugins.Installation
	if name, disable := mux.Vars(r)["name"]; disable {
		plugin, err = s.webPlugins.Disable(name)
	} else {
		var request webplugins.InstallRequest
		body := http.MaxBytesReader(w, r.Body, maxWebPluginRequestBytes)
		if err := json.UnmarshalRead(body, &request, json.RejectUnknownMembers(true)); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				s.writeErrorResponse(w, http.StatusRequestEntityTooLarge, "web plugin request exceeds 12 MiB", nil)
			} else {
				s.writeErrorResponse(w, http.StatusBadRequest, "invalid web plugin upload", nil)
			}
			return
		}
		if request.Manifest.Service != nil {
			// Even a trusted page in an administrator's browser must not be
			// able to turn a cookie into permission to execute a server process.
			if !s.webPluginServicesAllowed() {
				s.writeErrorResponse(w, http.StatusForbidden, "plugin services require authenticated web access and KODELET_ALLOW_WEB_PLUGIN_SERVICES=1 on the daemon", nil)
				return
			}
			if !serviceInstallAuthorized(r) {
				s.writeErrorResponse(w, http.StatusForbidden, "install services with the CLI and an administrator bearer credential", nil)
				return
			}
		}
		plugin, err = s.webPlugins.Install(request)
	}
	if err != nil {
		s.writeWebPluginError(w, err)
		return
	}
	// Reap the previous generation only after the registry change commits.
	s.webPluginServices.Stop(plugin.Name)
	s.writeJSONResponse(w, plugin)
}

func (s *Server) writeWebPluginError(w http.ResponseWriter, err error) {
	var invalid webplugins.InvalidError
	switch {
	case errors.As(err, &invalid):
		s.writeErrorResponse(w, http.StatusBadRequest, invalid.Error(), nil)
	case errors.Is(err, webplugins.ErrBundleTooLarge), errors.Is(err, webplugins.ErrServerTooLarge):
		s.writeErrorResponse(w, http.StatusRequestEntityTooLarge, err.Error(), nil)
	case errors.Is(err, webplugins.ErrNotFound), errors.Is(err, os.ErrNotExist):
		s.writeErrorResponse(w, http.StatusNotFound, webplugins.ErrNotFound.Error(), nil)
	default:
		s.writeErrorResponse(w, http.StatusInternalServerError, "could not access web plugin storage", err)
	}
}

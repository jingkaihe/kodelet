package controlplane

import (
	"encoding/json/v2"
	"mime"
	"net/http"
	"os"
	"strings"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/logger"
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
	api.HandleFunc("/admin/web-plugins/{name}/uninstall", s.requireRole(RoleAdmin, s.handleWebPluginUninstall)).Methods("POST")
}

func (s *Server) webPluginServicesAllowed() bool {
	return s.config.WebPluginServicesEnabled && s.config.resolvedWebAuthMode() != WebAuthModeNone
}

func (s *Server) hasServiceEndpoint(m webplugins.Manifest) bool {
	_, configured := s.webPluginServices.HTTP[m.Name]
	return m.Service.Transport != "http" || configured
}

// RoleAdmin is already required. A browser session must not authorize a service install.
func serviceInstallAuthorized(r *http.Request) bool {
	authorization, ok := explicitAuthorizationHeader(r)
	scheme, token, _ := strings.Cut(authorization, " ")
	return ok && strings.EqualFold(scheme, "Bearer") && token != "" && len(r.Header.Values("Origin")) == 0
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
		servicesAllowed := s.webPluginServicesAllowed()
		active := []webPluginDescriptor{}
		for _, p := range installed {
			if p.Enabled && (p.Service == nil || servicesAllowed && s.hasServiceEndpoint(p.Manifest)) {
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

// Require JSON even for disable, which has no payload, to exclude HTML forms.
func (s *Server) requireWebPluginJSON(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		s.writeErrorResponse(w, http.StatusUnsupportedMediaType, "expected application/json", nil)
		return false
	}
	return true
}

func (s *Server) readWebPluginJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64, invalid, oversized string) bool {
	body := http.MaxBytesReader(w, r.Body, limit)
	err := json.UnmarshalRead(body, dst, json.RejectUnknownMembers(true))
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		s.writeErrorResponse(w, http.StatusRequestEntityTooLarge, oversized, nil)
	} else {
		s.writeErrorResponse(w, http.StatusBadRequest, invalid, nil)
	}
	return false
}

func (s *Server) handleWebPluginChange(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebPluginJSON(w, r) {
		return
	}
	var plugin webplugins.Installation
	var err error
	if name, disable := mux.Vars(r)["name"]; disable {
		plugin, err = s.webPlugins.Disable(name)
	} else {
		var request webplugins.InstallRequest
		if !s.readWebPluginJSON(w, r, &request, maxWebPluginRequestBytes, "invalid web plugin upload", "web plugin request exceeds 12 MiB") {
			return
		}
		if request.Manifest.Service != nil {
			if !s.webPluginServicesAllowed() {
				s.writeErrorResponse(w, http.StatusForbidden, "plugin services require authenticated web access and serve.web_plugin_services.enabled: true on the daemon", nil)
				return
			}
			if !serviceInstallAuthorized(r) {
				s.writeErrorResponse(w, http.StatusForbidden, "install services with the CLI and an administrator bearer credential", nil)
				return
			}
			if !s.hasServiceEndpoint(request.Manifest) {
				s.writeErrorResponse(w, http.StatusBadRequest, "configure the plugin under serve.web_plugin_services.http before installing", nil)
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

func (s *Server) handleWebPluginUninstall(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebPluginJSON(w, r) {
		return
	}
	var request webplugins.UninstallRequest
	if !s.readWebPluginJSON(w, r, &request, 1<<10, "invalid web plugin uninstall request", "web plugin uninstall request is too large") {
		return
	}
	name := mux.Vars(r)["name"]
	err := s.webPlugins.Uninstall(name)
	// A purge can also delete data that an earlier uninstall kept.
	missing := errors.Is(err, webplugins.ErrNotFound) || errors.Is(err, os.ErrNotExist)
	if err != nil && (!missing || !request.Purge) {
		s.writeWebPluginError(w, err)
		return
	}
	// Reap the service after the registry change commits, so that no call can
	// restart it, and before deleting the data that it has open.
	s.webPluginServices.Stop(name)
	result := webplugins.Removal{Name: name, Uninstalled: !missing}
	if !request.Purge {
		kept, err := s.webPlugins.HasData(name)
		if err != nil {
			logger.G(r.Context()).WithError(err).WithField("plugin", name).Warn("failed to check for an uninstalled web plugin's data")
		}
		if kept {
			result.Data = "kept"
		}
		s.writeJSONResponse(w, result)
		return
	}
	deleted, err := s.webPlugins.DeleteData(name)
	switch {
	case errors.Is(err, webplugins.ErrInstalled):
		s.writeErrorResponse(w, http.StatusConflict, "the plugin was installed again, so its data was kept", nil)
	case err != nil:
		s.writeErrorResponse(w, http.StatusInternalServerError, "the plugin is uninstalled, but its data could not be deleted; purge it again to retry", err)
	case missing && !deleted:
		s.writeWebPluginError(w, webplugins.ErrNotFound)
	default:
		if deleted {
			result.Data = "deleted"
		}
		s.writeJSONResponse(w, result)
	}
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

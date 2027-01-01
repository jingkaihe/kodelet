package controlplane

import (
	"encoding/json/v2"
	"mime"
	"net/http"
	"os"
	"strings"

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
	RunnerRPC  bool   `json:"runnerRpc,omitempty"`
}

func (s *Server) setupWebPluginRoutes(api *mux.Router) {
	api.HandleFunc("/web-plugins", s.requireRole(RoleUser, s.listWebPlugins(false))).Methods("GET")
	api.HandleFunc("/web-plugins/{name}/{digest}.js", s.requireRole(RoleUser, s.handleWebPluginBundle)).Methods("GET")
	api.HandleFunc("/web-plugins/{name}/{digest}/rpc", s.requireRole(RoleUser, s.handleWebPluginRPC)).Methods("POST")
	api.HandleFunc("/web-plugins/{name}/{digest}/runner-rpc", s.requireRole(RoleTerminal, s.handleWebPluginRunnerRPC)).Methods("POST")
	api.HandleFunc("/web-plugins/{name}/{digest}/errors", s.requireRole(RoleUser, s.reportWebPluginError)).Methods("POST")
	api.HandleFunc("/admin/web-plugins", s.requireRole(RoleAdmin, s.listWebPlugins(true))).Methods("GET")
	api.HandleFunc("/admin/web-plugins", s.requireRole(RoleAdmin, s.handleWebPluginInstall)).Methods("POST")
	api.HandleFunc("/admin/web-plugins/{name}/enable", s.requireRole(RoleAdmin, s.setWebPluginEnabled(true))).Methods("POST")
	api.HandleFunc("/admin/web-plugins/{name}/disable", s.requireRole(RoleAdmin, s.setWebPluginEnabled(false))).Methods("POST")
	api.HandleFunc("/admin/web-plugins/{name}/uninstall", s.requireRole(RoleAdmin, s.handleWebPluginUninstall)).Methods("POST")
}

func (s *Server) webPluginServicesAllowed() bool {
	return s.config.WebPluginServicesEnabled && s.config.resolvedWebAuthMode() != WebAuthModeNone
}

func (s *Server) hasServiceEndpoint(m webplugins.Manifest) bool {
	_, configured := s.webPluginServices.HTTP[m.Name]
	return m.Service.Transport != "http" || configured
}

// RoleAdmin is already required. Browser sessions may not add server or runner access.
func privilegedInstallAuthorized(r *http.Request) bool {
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
			for i, p := range installed {
				installed[i].Errors = s.webPluginErrors.List(p.Name, p.Digest)
			}
			s.writeJSONResponse(w, map[string]any{"plugins": installed})
			return
		}
		servicesAllowed := s.webPluginServicesAllowed()
		active := []webPluginDescriptor{}
		for _, p := range installed {
			if p.Enabled && (p.Service == nil || servicesAllowed && s.hasServiceEndpoint(p.Manifest)) &&
				(p.RunnerRPC == nil || s.config.resolvedWebAuthMode() != WebAuthModeNone) {
				active = append(active, webPluginDescriptor{
					Name: p.Name, APIVersion: p.APIVersion, Digest: p.Digest, Service: p.Service != nil,
					RunnerRPC: p.RunnerRPC != nil,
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

// reportWebPluginError records why a plugin failed on a signed-in user's page.
func (s *Server) reportWebPluginError(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebPluginJSON(w, r) {
		return
	}
	var request struct {
		Message string `json:"message"`
	}
	const invalid = "invalid web plugin error report"
	if !s.readWebPluginJSON(w, r, &request, 8<<10, invalid, invalid) {
		return
	}
	// Only the installed version can be reported, which also bounds the log.
	vars := mux.Vars(r)
	if _, err := s.webPlugins.Bundle(vars["name"], vars["digest"]); err != nil {
		s.writeWebPluginError(w, err)
		return
	}
	s.webPluginErrors.Add(vars["name"], vars["digest"], request.Message)
	w.WriteHeader(http.StatusNoContent)
}

// Require JSON even for requests without a payload, to exclude HTML forms.
func (s *Server) requireWebPluginJSON(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		s.writeErrorResponse(w, http.StatusUnsupportedMediaType, "expected application/json", nil)
		return false
	}
	return true
}

func decodeWebPluginJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	body := http.MaxBytesReader(w, r.Body, limit)
	return json.UnmarshalRead(body, dst, json.RejectUnknownMembers(true))
}

func (s *Server) readWebPluginJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64, invalid, oversized string) bool {
	err := decodeWebPluginJSON(w, r, dst, limit)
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

// requireWebPluginAccess checks the configured transports at install and enable time.
func (s *Server) requireWebPluginAccess(w http.ResponseWriter, m webplugins.Manifest) bool {
	switch {
	case m.RunnerRPC != nil && s.config.resolvedWebAuthMode() == WebAuthModeNone:
		s.writeErrorResponse(w, http.StatusForbidden, "runner RPC requires authenticated web access", nil)
		return false
	case m.Service == nil:
		return true
	case !s.webPluginServicesAllowed():
		s.writeErrorResponse(w, http.StatusForbidden, "plugin services require authenticated web access and serve.web_plugin_services.enabled: true on the daemon", nil)
		return false
	case !s.hasServiceEndpoint(m):
		s.writeErrorResponse(w, http.StatusBadRequest, "configure the plugin under serve.web_plugin_services.http first", nil)
		return false
	}
	return true
}

func (s *Server) handleWebPluginInstall(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebPluginJSON(w, r) {
		return
	}
	var request webplugins.InstallRequest
	if !s.readWebPluginJSON(w, r, &request, maxWebPluginRequestBytes, "invalid web plugin upload", "web plugin request exceeds 12 MiB") {
		return
	}
	if !s.requireWebPluginAccess(w, request.Manifest) {
		return
	}
	if (request.Manifest.Service != nil || request.Manifest.RunnerRPC != nil) && !privilegedInstallAuthorized(r) {
		s.writeErrorResponse(w, http.StatusForbidden, "install services or runner RPC with the CLI and an administrator bearer credential", nil)
		return
	}
	plugin, err := s.webPlugins.Install(request)
	if err != nil {
		s.writeWebPluginError(w, err)
		return
	}
	// Reap the previous generation only after the registry change commits.
	s.webPluginServices.Stop(plugin.Name)
	s.writeJSONResponse(w, plugin)
}

// A browser session may enable a service, unlike installing one: an administrator
// already approved this exact version with a bearer credential.
func (s *Server) setWebPluginEnabled(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requireWebPluginJSON(w, r) {
			return
		}
		name := mux.Vars(r)["name"]
		if enabled {
			installed, err := s.webPlugins.List()
			if err != nil {
				s.writeWebPluginError(w, err)
				return
			}
			for _, p := range installed {
				if p.Name == name && !s.requireWebPluginAccess(w, p.Manifest) {
					return
				}
			}
		}
		plugin, err := s.webPlugins.SetEnabled(name, enabled)
		if err != nil {
			s.writeWebPluginError(w, err)
			return
		}
		s.webPluginServices.Stop(name)
		s.writeJSONResponse(w, plugin)
	}
}

func (s *Server) handleWebPluginUninstall(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebPluginJSON(w, r) {
		return
	}
	var request struct {
		Purge bool `json:"purge"`
	}
	const invalid = "invalid web plugin uninstall request"
	if !s.readWebPluginJSON(w, r, &request, 1<<10, invalid, invalid) {
		return
	}
	name := mux.Vars(r)["name"]
	err := s.webPlugins.Uninstall(name)
	// Once unregistered, the service cannot restart. Reap it before deleting its data.
	s.webPluginServices.Stop(name)
	if request.Purge && (err == nil || errors.Is(err, webplugins.ErrNotFound)) {
		// An earlier uninstall may have kept data. Having none is only an error
		// if there was no plugin either.
		if purgeErr := s.webPlugins.DeleteData(name); err != nil || !errors.Is(purgeErr, webplugins.ErrNotFound) {
			err = purgeErr
		}
	}
	if err != nil {
		s.writeWebPluginError(w, err)
		return
	}
	s.writeJSONResponse(w, map[string]string{"name": name})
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

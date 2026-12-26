package controlplane

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/pkg/errors"
)

const (
	maxPanelErrors      = 20
	maxPanelErrorLength = 1000
)

func (s *Server) setupProjectPanelRoutes(api *mux.Router) {
	api.HandleFunc("/projects/{id}/panels", s.projectHandler(s.listPanels)).Methods("GET")
	api.HandleFunc("/projects/{id}/panels/{name}", s.projectHandler(s.uploadPanel)).Methods("PUT")
	api.HandleFunc("/project-panels/{id}", s.projectHandler(s.updatePanel)).Methods("PATCH")
	api.HandleFunc("/project-panels/{id}", s.projectHandler(s.deletePanel)).Methods("DELETE")
	api.HandleFunc("/project-panels/{id}/versions", s.projectHandler(s.listPanelVersions)).Methods("GET")
	api.HandleFunc("/project-panels/{id}/restore", s.projectHandler(s.restorePanel)).Methods("POST")
	api.HandleFunc("/project-panels/{id}/sites", s.projectHandler(s.approvePanelSites)).Methods("PUT")
	api.HandleFunc("/project-panels/{id}/errors", s.projectHandler(s.reportPanelError)).Methods("POST")
	api.HandleFunc("/project-panels/{id}/items", s.projectHandler(s.getPanelItems)).Methods("GET")
	api.HandleFunc("/project-panels/{id}/items/apply", s.projectHandler(s.applyPanelItems)).Methods("POST")
	api.HandleFunc("/project-panels/{id}/items/delete", s.projectHandler(s.deletePanelItems)).Methods("POST")
	api.HandleFunc("/project-panels/{id}/document/{fingerprint}", s.requireRole(RoleUser, s.servePanelDocument)).Methods("GET")
}

// shownPanel is a panel with the address of the document that shows it now,
// which changes with its version, its approved sites and the bridge.
type shownPanel struct {
	projects.Panel
	Document string `json:"document"`
}

func (s *Server) showPanel(ctx context.Context, panel projects.Panel) (shownPanel, error) {
	compressed, err := s.projects.PanelHTML(ctx, panel.ID, panel.Version)
	return shownPanel{
		Panel:    panel,
		Document: "/api/project-panels/" + panel.ID + "/document/" + panels.Fingerprint(compressed, panel.UsableSites()),
	}, err
}

func (s *Server) servePanelDocument(w http.ResponseWriter, r *http.Request) {
	panel, err := s.projects.GetPanel(r.Context(), mux.Vars(r)["id"])
	var compressed, html []byte
	if err == nil {
		compressed, err = s.projects.PanelHTML(r.Context(), panel.ID, panel.Version)
	}
	if err == nil && panels.Fingerprint(compressed, panel.UsableSites()) != mux.Vars(r)["fingerprint"] {
		// Never answer with other content under an address that browsers keep.
		err = projects.ErrPanelNotFound
	}
	if err == nil {
		html, err = panels.Decompress(compressed)
	}
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	panels.NewDocument(html, panel.UsableSites()).ServeHTTP(w, r)
}

func (s *Server) listPanels(_ http.ResponseWriter, r *http.Request) (any, error) {
	list, err := s.projects.ListPanels(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		return nil, err
	}
	shown := make([]shownPanel, len(list))
	for i, panel := range list {
		if shown[i], err = s.showPanel(r.Context(), panel); err != nil {
			return nil, err
		}
	}
	return map[string]any{"panels": shown}, nil
}

// uploadPanel publishes the HTML in the request's body for a signed-in user.
func (s *Server) uploadPanel(w http.ResponseWriter, r *http.Request) (any, error) {
	html, err := io.ReadAll(http.MaxBytesReader(w, r.Body, panels.MaxHTMLBytes))
	if err != nil {
		return nil, projects.Invalidf("the panel can have at most %d MiB", panels.MaxHTMLBytes>>20)
	}
	compressed, err := panels.Compress(html)
	if err != nil {
		return nil, projects.Invalidf("%v", err)
	}
	title := r.URL.Query().Get("title")
	panel, err := s.savePanel(r.Context(), mux.Vars(r)["id"], projectActor(r), projects.PanelApplyRequest{
		Name: mux.Vars(r)["name"], Title: &title, Sites: r.URL.Query()["site"], HTML: compressed,
	})
	if err != nil {
		return nil, err
	}
	return s.showPanel(r.Context(), panel)
}

func (s *Server) savePanel(ctx context.Context, projectID, actor string, request projects.PanelApplyRequest) (projects.Panel, error) {
	return s.changedPanel(s.projects.SavePanel(ctx, projectID, actor, request))
}

// changedPanel tells open pages about a saved change.
func (s *Server) changedPanel(panel projects.Panel, err error) (projects.Panel, error) {
	if err == nil {
		s.projectWatchers.publishPanels(panel.ProjectID)
	}
	return panel, err
}

func (s *Server) updatePanel(w http.ResponseWriter, r *http.Request) (any, error) {
	var settings projects.PanelSettings
	if err := decodeProjectRequest(w, r, &settings); err != nil {
		return nil, err
	}
	panel, err := s.changedPanel(s.projects.UpdatePanel(r.Context(), mux.Vars(r)["id"], settings))
	if err != nil {
		return nil, err
	}
	return s.showPanel(r.Context(), panel)
}

func (s *Server) deletePanel(_ http.ResponseWriter, r *http.Request) (any, error) {
	panel, err := s.projects.GetPanel(r.Context(), mux.Vars(r)["id"])
	if err == nil {
		err = s.projects.DeletePanel(r.Context(), panel.ID)
	}
	_, err = s.changedPanel(panel, err)
	return nil, err
}

func (s *Server) listPanelVersions(_ http.ResponseWriter, r *http.Request) (any, error) {
	versions, err := s.projects.PanelVersions(r.Context(), mux.Vars(r)["id"])
	return map[string]any{"versions": versions}, err
}

func (s *Server) restorePanel(w http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		Version int64 `json:"version"`
	}
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	panel, err := s.changedPanel(s.projects.RestorePanel(r.Context(), mux.Vars(r)["id"], projectActor(r), request.Version))
	if err != nil {
		return nil, err
	}
	return s.showPanel(r.Context(), panel)
}

// approvePanelSites is how a user lets a panel reach sites. No tool calls it.
func (s *Server) approvePanelSites(w http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		Sites []string `json:"sites"`
	}
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	panel, err := s.changedPanel(s.projects.ApproveSites(r.Context(), mux.Vars(r)["id"], request.Sites))
	if err != nil {
		return nil, err
	}
	return s.showPanel(r.Context(), panel)
}

func (s *Server) getPanelItems(_ http.ResponseWriter, r *http.Request) (any, error) {
	panel, err := s.projects.GetPanel(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		return nil, err
	}
	return s.projects.GetItems(r.Context(), panel.ProjectID, projects.GetRequest{Collection: r.URL.Query().Get("collection")}, 0)
}

// applyPanelItems and deletePanelItems take the project from the panel, so a
// panel cannot name another one. A panel cannot change definitions either.
func (s *Server) applyPanelItems(w http.ResponseWriter, r *http.Request) (any, error) {
	request, err := decodeProjectData[projects.ApplyRequest](http.MaxBytesReader(w, r.Body, maxProjectDataRequestBytes))
	if err == nil && request.Definition != nil {
		err = projects.Invalidf("a panel cannot change what a collection means")
	}
	if err != nil {
		return nil, err
	}
	panel, err := s.projects.GetPanel(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		return nil, err
	}
	return s.applyProjectData(r.Context(), panel.ProjectID, projectActor(r), request)
}

func (s *Server) deletePanelItems(w http.ResponseWriter, r *http.Request) (any, error) {
	request, err := decodeProjectData[projects.DeleteRequest](http.MaxBytesReader(w, r.Body, maxProjectDataRequestBytes))
	if err != nil {
		return nil, err
	}
	panel, err := s.projects.GetPanel(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		return nil, err
	}
	return s.deleteProjectItems(r.Context(), panel.ProjectID, projectActor(r), request)
}

func (s *Server) reportPanelError(w http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		Version int64  `json:"version"`
		Message string `json:"message"`
	}
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	panel, err := s.projects.GetPanel(r.Context(), mux.Vars(r)["id"])
	if err == nil && request.Version == panel.Version {
		s.panelErrors.add(panel, request.Message)
	}
	return nil, err
}

// panelErrors remembers what panels reported to their users, so that an agent
// can fix them. A new version starts again.
type panelErrors struct {
	mu     sync.Mutex
	panels map[string]*reportedErrors
}

type reportedErrors struct {
	version int64
	errors  []projects.PanelError
}

func (e *panelErrors) add(panel projects.Panel, message string) {
	if len(message) > maxPanelErrorLength {
		message = strings.ToValidUTF8(message[:maxPanelErrorLength], "")
	}
	if message = strings.TrimSpace(message); message == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.panels == nil {
		e.panels = make(map[string]*reportedErrors)
	}
	reported := e.panels[panel.ID]
	if reported == nil || reported.version != panel.Version {
		reported = &reportedErrors{version: panel.Version}
		e.panels[panel.ID] = reported
	}
	now := time.Now().UTC()
	for i := range reported.errors {
		if reported.errors[i].Message == message {
			reported.errors[i].Count++
			reported.errors[i].LastSeen = now
			return
		}
	}
	reported.errors = append(reported.errors, projects.PanelError{Message: message, Count: 1, LastSeen: now})
	reported.errors = reported.errors[max(0, len(reported.errors)-maxPanelErrors):]
}

func (e *panelErrors) list(panel projects.Panel) []projects.PanelError {
	e.mu.Lock()
	defer e.mu.Unlock()
	if reported := e.panels[panel.ID]; reported != nil && reported.version == panel.Version {
		return slices.Clone(reported.errors)
	}
	return nil
}

func (s *Server) getPanelForAgent(ctx context.Context, projectID string, request projects.PanelGetRequest) (projects.PanelGetResult, error) {
	var result projects.PanelGetResult
	if request.Name == "" {
		var err error
		result.Panels, err = s.projects.ListPanels(ctx, projectID)
		return result, err
	}
	panel, err := s.projects.FindPanel(ctx, projectID, request.Name)
	if errors.Is(err, projects.ErrPanelNotFound) {
		return result, projects.Invalidf("there is no panel %q; call panel_get without a name to list them", request.Name)
	}
	if err != nil {
		return result, err
	}
	result.Panel, result.Errors = &panel, s.panelErrors.list(panel)
	if request.HTML {
		if request.Version == 0 {
			request.Version = panel.Version
		}
		result.HTML, err = s.projects.PanelHTML(ctx, panel.ID, request.Version)
	}
	return result, err
}

func (s *Server) applyPanelForAgent(ctx context.Context, projectID, actor string, request projects.PanelApplyRequest) (projects.PanelApplyResult, error) {
	panel, err := s.savePanel(ctx, projectID, actor, request)
	if err != nil {
		return projects.PanelApplyResult{}, err
	}
	base := ""
	if s.config != nil {
		base = strings.TrimRight(s.config.PublicBaseURL, "/")
	}
	return projects.PanelApplyResult{
		Version:       panel.Version,
		URL:           base + "/projects/" + url.PathEscape(projectID) + "/panels/" + panel.Name,
		NeedsApproval: append([]string{}, panel.UnapprovedSites()...),
	}, nil
}

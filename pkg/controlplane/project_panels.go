package controlplane

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/pkg/errors"
)

const (
	maxPanelErrors      = 20
	maxPanelErrorLength = 1000
)

func (s *Server) setupProjectPanelRoutes(api *mux.Router) {
	api.HandleFunc("/projects/{id}/sidebar", s.projectHandler(s.getProjectSidebar)).Methods("GET")
	api.HandleFunc("/projects/{id}/panels", s.projectHandler(s.listPanels)).Methods("GET")
	api.HandleFunc("/projects/{id}/panels/{name}", s.projectHandler(s.uploadPanel)).Methods("PUT")
	api.HandleFunc("/projects/{id}/panel-templates", s.projectHandler(s.listPanelTemplates)).Methods("GET")
	api.HandleFunc("/projects/{id}/panel-templates", s.projectHandler(s.addPanelFromTemplate)).Methods("POST")
	api.HandleFunc("/project-panels/{id}", s.projectHandler(s.updatePanel)).Methods("PATCH")
	api.HandleFunc("/project-panels/{id}", s.projectHandler(s.deletePanel)).Methods("DELETE")
	api.HandleFunc("/project-panels/{id}/versions", s.projectHandler(s.listPanelVersions)).Methods("GET")
	api.HandleFunc("/project-panels/{id}/restore", s.projectHandler(s.restorePanel)).Methods("POST")
	api.HandleFunc("/project-panels/{id}/sites", s.projectHandler(s.approvePanelSites)).Methods("PUT")
	api.HandleFunc("/project-panels/{id}/errors", s.projectHandler(s.reportPanelError)).Methods("POST")
	api.HandleFunc("/project-panels/{id}/items", s.projectHandler(s.getPanelItems)).Methods("GET")
	api.HandleFunc("/project-panels/{id}/items/apply", s.projectHandler(userRequest(s.applyPanelItems))).Methods("POST")
	api.HandleFunc("/project-panels/{id}/items/delete", s.projectHandler(userRequest(s.deletePanelItems))).Methods("POST")
	api.HandleFunc("/project-panels/{id}/document/{fingerprint}", s.projectHandler(s.getPanelDocument)).Methods("GET")
}

func (s *Server) getProjectSidebar(_ http.ResponseWriter, r *http.Request) (any, error) {
	sections, err := s.projects.Sidebar(r.Context(), mux.Vars(r)["id"])
	return map[string]any{"sections": sections}, err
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

func (s *Server) getPanelDocument(_ http.ResponseWriter, r *http.Request) (any, error) {
	panel, err := s.projects.GetPanel(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		return nil, err
	}
	compressed, err := s.projects.PanelHTML(r.Context(), panel.ID, panel.Version)
	if err != nil {
		return nil, err
	}
	if panels.Fingerprint(compressed, panel.UsableSites()) != mux.Vars(r)["fingerprint"] {
		// Never answer with other content under an address that browsers keep.
		return nil, projects.ErrPanelNotFound
	}
	html, err := panels.Decompress(compressed)
	return panels.NewDocument(html, panel.UsableSites()), err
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
	panel, _, err := s.savePanel(r.Context(), mux.Vars(r)["id"], projectActor(r), projects.PanelApplyRequest{
		Name: mux.Vars(r)["name"], Title: &title, Sites: r.URL.Query()["site"], HTML: compressed,
	})
	if err != nil {
		return nil, err
	}
	return s.showPanel(r.Context(), panel)
}

// savePanel publishes a panel and tells open pages.
func (s *Server) savePanel(ctx context.Context, projectID, actor string, request projects.PanelApplyRequest) (panel projects.Panel, created []string, err error) {
	panel, created, err = s.projects.SavePanel(ctx, projectID, actor, request)
	if err != nil {
		return panel, nil, err
	}
	s.projectWatchers.publishPanels(projectID)
	for _, collection := range created {
		s.projectWatchers.publish(projectID, collection)
	}
	return panel, created, nil
}

type offeredTemplate struct {
	tools.PanelTemplate
	Added bool `json:"added"`
}

func (s *Server) listPanelTemplates(_ http.ResponseWriter, r *http.Request) (any, error) {
	offered, err := s.panelTemplates(r, "")
	if err != nil {
		return nil, err
	}
	existing, err := s.projects.ListPanels(r.Context(), mux.Vars(r)["id"])
	templates := make([]offeredTemplate, len(offered.Templates))
	for i, template := range offered.Templates {
		templates[i] = offeredTemplate{template, slices.ContainsFunc(existing, func(panel projects.Panel) bool {
			return panel.Name == path.Base(template.ID)
		})}
	}
	return map[string]any{"templates": templates}, err
}

func (s *Server) addPanelFromTemplate(w http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		ID string `json:"id"`
	}
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	if request.ID == "" {
		return nil, projects.Invalidf("id is required")
	}
	offered, err := s.panelTemplates(r, request.ID)
	if err != nil {
		return nil, err
	}
	copied := *offered.Panel
	copied.Name = path.Base(request.ID)
	panel, _, err := s.savePanel(r.Context(), mux.Vars(r)["id"], projectActor(r), copied)
	var conflict *projects.ConflictError
	if errors.As(err, &conflict) {
		return nil, projects.Invalidf("this project already has the panel %s; ask an agent to update it, or to add this one under another name", copied.Name)
	}
	if err != nil {
		return nil, err
	}
	return s.showPanel(r.Context(), panel)
}

// panelTemplates asks the runner and folder in the request, or else the
// project's own, what extensions offer.
func (s *Server) panelTemplates(r *http.Request, id string) (result runnerpayload.WorkspacePanelTemplatesResult, err error) {
	project, err := s.projects.Get(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		return result, err
	}
	query := r.URL.Query()
	if !query.Has("conversationId") && !query.Has("runnerId") {
		query = url.Values{"runnerId": {project.RunnerID}, "cwd": {project.CWD}, "profile": {project.Profile}, "environmentProfile": {project.EnvironmentProfile}}
	}
	selection := r.Clone(r.Context())
	selection.URL = &url.URL{RawQuery: query.Encode()}
	target, targetErr := s.resolveRunnerDiscoveryTarget(selection, true)
	if targetErr != nil {
		return result, projects.Invalidf("%s", targetErr.message)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	params := runnerpayload.WorkspacePanelTemplatesParams{ID: id, WorkspaceInventoryParams: protocol.WorkspaceInventoryParams{
		CWD: target.CWD, Profile: target.Profile, EnvironmentProfile: target.EnvironmentProfile,
	}}
	err = s.runnerRegistry.CallRunner(ctx, target.Runner.ID, target.Runner.Generation, protocol.MethodWorkspacePanelTemplates, params, &result)
	var refused *protocol.RPCError
	switch {
	case errors.Is(err, runnerregistry.ErrRunnerCapabilityUnsupported), errors.As(err, &refused) && refused.Code == protocol.ErrorCodeMethodNotFound:
		return result, projects.Invalidf("this runner is too old for panel templates; upgrade and restart it")
	case refused != nil:
		return result, projects.Invalidf("%s", refused.Message)
	case err != nil:
		return result, projects.Invalidf("the runner did not answer: %v", err)
	case id != "" && result.Panel == nil:
		return result, projects.Invalidf("the runner did not return the template")
	}
	return result, nil
}

// changedPanel tells open pages about a saved change, and answers with the panel.
func (s *Server) changedPanel(ctx context.Context, panel projects.Panel, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	s.projectWatchers.publishPanels(panel.ProjectID)
	return s.showPanel(ctx, panel)
}

func (s *Server) updatePanel(w http.ResponseWriter, r *http.Request) (any, error) {
	var settings projects.PanelSettings
	if err := decodeProjectRequest(w, r, &settings); err != nil {
		return nil, err
	}
	panel, err := s.projects.UpdatePanel(r.Context(), mux.Vars(r)["id"], settings)
	return s.changedPanel(r.Context(), panel, err)
}

func (s *Server) deletePanel(_ http.ResponseWriter, r *http.Request) (any, error) {
	projectID, err := s.projects.DeletePanel(r.Context(), mux.Vars(r)["id"])
	if err == nil {
		s.projectWatchers.publishPanels(projectID)
	}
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
	panel, err := s.projects.RestorePanel(r.Context(), mux.Vars(r)["id"], projectActor(r), request.Version)
	return s.changedPanel(r.Context(), panel, err)
}

// approvePanelSites is how a user lets a panel reach sites. No tool calls it.
func (s *Server) approvePanelSites(w http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		Sites []string `json:"sites"`
	}
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	panel, err := s.projects.ApproveSites(r.Context(), mux.Vars(r)["id"], request.Sites)
	return s.changedPanel(r.Context(), panel, err)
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
func (s *Server) applyPanelItems(ctx context.Context, panelID, actor string, request projects.ApplyRequest) (any, error) {
	if request.Definition != nil {
		return nil, projects.Invalidf("a panel cannot change what a collection means")
	}
	panel, err := s.projects.GetPanel(ctx, panelID)
	if err != nil {
		return nil, err
	}
	return s.applyProjectData(ctx, panel.ProjectID, actor, request)
}

func (s *Server) deletePanelItems(ctx context.Context, panelID, actor string, request projects.DeleteRequest) (any, error) {
	panel, err := s.projects.GetPanel(ctx, panelID)
	if err != nil {
		return nil, err
	}
	return s.deleteProjectItems(ctx, panel.ProjectID, actor, request)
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

func (s *Server) getPanelForAgent(ctx context.Context, projectID, _ string, request projects.PanelGetRequest) (projects.PanelGetResult, error) {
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
	panel, created, err := s.savePanel(ctx, projectID, actor, request)
	if err != nil {
		return projects.PanelApplyResult{}, err
	}
	base := ""
	if s.config != nil {
		base = strings.TrimRight(s.config.PublicBaseURL, "/")
	}
	return projects.PanelApplyResult{
		Version:        panel.Version,
		NewCollections: created,
		URL:            base + "/projects/" + url.PathEscape(projectID) + "/panels/" + panel.Name,
		NeedsApproval:  append([]string{}, panel.UnapprovedSites()...),
	}, nil
}

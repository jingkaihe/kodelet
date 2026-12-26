package controlplane

import (
	"context"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/pkg/errors"
)

const (
	maxProjectRequestBytes = 32 * 1024
	projectFolderTimeout   = 20 * time.Second
)

var (
	errProjectsUnavailable = errors.New("projects are unavailable")
	errProjectMismatch     = errors.New("projectId applies only to a new conversation; change the conversation's project instead")
)

// invalidProjectError reports settings that the client can correct.
type invalidProjectError struct{ error }

type projectListResponse struct {
	Projects []projects.Project `json:"projects"`
}

type conversationProjectRequest struct {
	ProjectID string `json:"projectId"`
}

func (s *Server) setupProjectRoutes(api *mux.Router) {
	api.HandleFunc("/projects", s.requireRole(RoleUser, s.handleListProjects)).Methods("GET")
	api.HandleFunc("/projects", s.requireRole(RoleUser, s.handleCreateProject)).Methods("POST")
	api.HandleFunc("/projects/{id}", s.requireRole(RoleUser, s.handleGetProject)).Methods("GET")
	api.HandleFunc("/projects/{id}", s.requireRole(RoleUser, s.handleUpdateProject)).Methods("PATCH")
	api.HandleFunc("/projects/{id}", s.requireRole(RoleUser, s.handleDeleteProject)).Methods("DELETE")
	api.HandleFunc("/conversations/{id}/project", s.requireRole(RoleUser, s.handleSetConversationProject)).Methods("PUT")
	api.HandleFunc("/conversations/{id}/project", s.requireRole(RoleUser, s.handleRemoveConversationProject)).Methods("DELETE")
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	if s.projects == nil {
		s.writeProjectError(w, errProjectsUnavailable)
		return
	}
	list, err := s.projects.List(r.Context())
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	s.writeJSONResponse(w, projectListResponse{Projects: list})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	project, err := s.project(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	s.writeJSONResponse(w, project)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var request projects.CreateRequest
	if err := decodeUserAuthJSON(w, r, maxProjectRequestBytes, &request); err != nil {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid project request", err)
		return
	}
	if s.projects == nil {
		s.writeProjectError(w, errProjectsUnavailable)
		return
	}
	settings, err := s.resolveProjectSettings(r.Context(), projects.Settings{}, request.Settings)
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	request.Settings = settings
	project, err := s.projects.Create(r.Context(), request)
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	s.writeJSONResponse(w, project)
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	var request projects.UpdateRequest
	if err := decodeUserAuthJSON(w, r, maxProjectRequestBytes, &request); err != nil {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid project request", err)
		return
	}
	current, err := s.project(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	settings, err := s.resolveProjectSettings(r.Context(), current.Settings(), request.Apply(current.Settings()))
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	project, err := s.projects.Update(r.Context(), current.ID, settings)
	if err != nil {
		s.writeProjectError(w, err)
		return
	}
	s.writeJSONResponse(w, project)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	if s.projects == nil {
		s.writeProjectError(w, errProjectsUnavailable)
		return
	}
	if err := s.projects.Delete(r.Context(), mux.Vars(r)["id"]); err != nil {
		s.writeProjectError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSetConversationProject(w http.ResponseWriter, r *http.Request) {
	var request conversationProjectRequest
	if err := decodeUserAuthJSON(w, r, maxProjectRequestBytes, &request); err != nil {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid project request", err)
		return
	}
	request.ProjectID = strings.TrimSpace(request.ProjectID)
	if request.ProjectID == "" {
		s.writeErrorResponse(w, http.StatusBadRequest, "projectId is required", nil)
		return
	}
	if s.projects == nil {
		s.writeProjectError(w, errProjectsUnavailable)
		return
	}
	if err := s.projects.Assign(r.Context(), mux.Vars(r)["id"], request.ProjectID); err != nil {
		s.writeProjectError(w, err)
		return
	}
	s.writeJSONResponse(w, request)
}

func (s *Server) handleRemoveConversationProject(w http.ResponseWriter, r *http.Request) {
	if s.projects == nil {
		s.writeProjectError(w, errProjectsUnavailable)
		return
	}
	if err := s.projects.Assign(r.Context(), mux.Vars(r)["id"], ""); err != nil {
		s.writeProjectError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) writeProjectError(w http.ResponseWriter, err error) {
	var invalid invalidProjectError
	switch {
	case errors.Is(err, projects.ErrNotFound), errors.Is(err, projects.ErrConversationNotFound):
		s.writeErrorResponse(w, http.StatusNotFound, err.Error(), nil)
	case errors.Is(err, projects.ErrActive):
		s.writeErrorResponse(w, http.StatusConflict, err.Error(), nil)
	case errors.Is(err, errProjectMismatch), errors.As(err, &invalid):
		s.writeErrorResponse(w, http.StatusBadRequest, err.Error(), nil)
	case errors.Is(err, errProjectsUnavailable):
		s.writeErrorResponse(w, http.StatusServiceUnavailable, err.Error(), nil)
	default:
		s.writeErrorResponse(w, http.StatusInternalServerError, "could not complete the project request", err)
	}
}

func (s *Server) project(ctx context.Context, id string) (projects.Project, error) {
	if s.projects == nil {
		return projects.Project{}, errProjectsUnavailable
	}
	return s.projects.Get(ctx, id)
}

// conversationProjectID returns a saved conversation's project for display.
func (s *Server) conversationProjectID(ctx context.Context, conversationID string) string {
	if s.projects == nil {
		return ""
	}
	projectID, _, err := s.projects.Membership(ctx, conversationID)
	if err != nil {
		logger.G(ctx).WithError(err).WithField("conversation_id", conversationID).Warn("failed to load the conversation's project")
	}
	return projectID
}

// resolveProjectSettings validates changed settings and saves the folder as the
// runner reports it, so it matches the folder that conversations record.
func (s *Server) resolveProjectSettings(ctx context.Context, current, next projects.Settings) (projects.Settings, error) {
	next.EnvironmentProfile = chat.NormalizeEnvironmentProfile(next.EnvironmentProfile)
	if strings.TrimSpace(next.RunnerID) == "" && strings.TrimSpace(next.CWD+next.EnvironmentProfile) != "" {
		next.RunnerID = s.EmbeddedRunnerStatus().RunnerID
	}
	next, err := next.Normalize()
	if err != nil {
		return next, invalidProjectError{err}
	}
	// A project can still be renamed while its runner is offline or removed.
	if next.RunnerID == "" || next.RunnerID == current.RunnerID && next.CWD == current.CWD {
		return next, nil
	}
	if s.runnerRegistry == nil {
		return next, invalidProjectError{errors.New("runners are unavailable")}
	}
	runner, found := s.runnerRegistry.Runner(next.RunnerID)
	if !found {
		return next, invalidProjectError{errors.Errorf("runner %q was not found", next.RunnerID)}
	}
	if next.CWD == "" {
		return next, nil
	}
	if !runner.Connected {
		if !path.IsAbs(next.CWD) {
			return next, invalidProjectError{errors.New("the runner is offline; use an absolute path for the folder")}
		}
		next.CWD = path.Clean(next.CWD)
		return next, nil
	}
	ctx, cancel := context.WithTimeout(ctx, projectFolderTimeout)
	defer cancel()
	params := protocol.WorkspaceCWDHintsParams{
		CWD:                next.CWD,
		EnvironmentProfile: next.EnvironmentProfile,
	}
	var folder protocol.WorkspaceCWDHintsResult
	if err := s.runnerRegistry.CallRunner(ctx, runner.ID, runner.Generation, protocol.MethodWorkspaceCWDHints, params, &folder); err != nil {
		return next, invalidProjectError{errors.Wrap(err, "could not use this folder")}
	}
	next.CWD = folder.BaseDir
	return next, nil
}

// newConversationProject returns the project a new conversation joins, and the
// one that supplies its omitted settings. Both are empty for a saved
// conversation, which keeps its own project and settings.
//
// A child joins its parent's project but takes no defaults from it, because its
// creator chooses where a child works.
func (s *Server) newConversationProject(ctx context.Context, req chat.ChatRequest) (projectID string, defaults projects.Project, err error) {
	requested := strings.TrimSpace(req.ProjectID)
	if s.projects == nil {
		if requested != "" {
			err = errProjectsUnavailable
		}
		return "", defaults, err
	}
	current, saved, err := s.projects.Membership(ctx, req.ConversationID)
	if err != nil {
		return "", defaults, err
	}
	if saved {
		if requested != "" && requested != current {
			err = errProjectMismatch
		}
		return "", defaults, err
	}
	if req.ParentConversationID != "" {
		parent, _, err := s.projects.Membership(ctx, req.ParentConversationID)
		if err == nil && requested != "" && requested != parent {
			err = invalidProjectError{errors.New("a child conversation uses its parent's project")}
		}
		return parent, defaults, err
	}
	if requested == "" {
		// An earlier first turn joined the project but failed before saving.
		requested = current
	}
	if requested == "" {
		return "", defaults, nil
	}
	defaults, err = s.projects.Get(ctx, requested)
	return defaults.ID, defaults, err
}

// applyProjectDefaults fills settings the request leaves out. The folder and
// environment profile belong to the project's runner, so naming another runner
// leaves them to that runner's defaults.
func applyProjectDefaults(req *chat.ChatRequest, project projects.Project) {
	fill := func(target *string, value string) {
		if strings.TrimSpace(*target) == "" {
			*target = value
		}
	}
	fill(&req.Profile, project.Profile)
	if runnerID := strings.TrimSpace(req.RunnerID); runnerID != "" && runnerID != project.RunnerID {
		return
	}
	fill(&req.RunnerID, project.RunnerID)
	fill(&req.CWD, project.CWD)
	fill(&req.EnvironmentProfile, project.EnvironmentProfile)
}

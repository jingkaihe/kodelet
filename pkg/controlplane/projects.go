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
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/pkg/errors"
)

const maxProjectRequestBytes = 32 * 1024

func (s *Server) setupProjectRoutes(api *mux.Router) {
	s.setupProjectDataRoutes(api)
	s.setupProjectPanelRoutes(api)
	api.HandleFunc("/projects", s.projectHandler(s.listProjects)).Methods("GET")
	api.HandleFunc("/projects", s.projectHandler(s.createProject)).Methods("POST")
	api.HandleFunc("/projects/{id}", s.projectHandler(s.getProject)).Methods("GET")
	api.HandleFunc("/projects/{id}", s.projectHandler(s.updateProject)).Methods("PATCH")
	api.HandleFunc("/projects/{id}", s.projectHandler(s.deleteProject)).Methods("DELETE")
	api.HandleFunc("/conversations/{id}/project", s.projectHandler(s.setConversationProject)).Methods("PUT")
	api.HandleFunc("/conversations/{id}/project", s.projectHandler(s.removeConversationProject)).Methods("DELETE")
}

// projectHandler answers a signed-in user with the result of handle, or with its
// error. A result is sent as JSON unless it is nil or writes its own response.
func (s *Server) projectHandler(handle func(http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc {
	return s.requireRole(RoleUser, func(w http.ResponseWriter, r *http.Request) {
		result, err := handle(w, r)
		if err != nil {
			s.writeProjectError(w, err)
			return
		}
		switch result := result.(type) {
		case nil:
			w.WriteHeader(http.StatusNoContent)
		case http.Handler:
			result.ServeHTTP(w, r)
		default:
			s.writeJSONResponse(w, result)
		}
	})
}

func (s *Server) writeProjectError(w http.ResponseWriter, err error) {
	var invalid *projects.InvalidError
	var conflict *projects.ConflictError
	switch {
	case errors.As(err, &conflict):
		encodeAuthJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "conflicts": conflict.Conflicts})
	case errors.Is(err, projects.ErrNotFound), errors.Is(err, projects.ErrConversationNotFound), errors.Is(err, projects.ErrPanelNotFound):
		s.writeErrorResponse(w, http.StatusNotFound, err.Error(), nil)
	case errors.Is(err, projects.ErrActive):
		s.writeErrorResponse(w, http.StatusConflict, err.Error(), nil)
	case errors.As(err, &invalid):
		s.writeErrorResponse(w, http.StatusBadRequest, err.Error(), nil)
	default:
		s.writeErrorResponse(w, http.StatusInternalServerError, "could not complete the project request", err)
	}
}

func decodeProjectRequest(w http.ResponseWriter, r *http.Request, request any) error {
	if err := decodeUserAuthJSON(w, r, maxProjectRequestBytes, request); err != nil {
		logger.G(r.Context()).WithError(err).Debug("invalid project request")
		return projects.Invalidf("invalid project request")
	}
	return nil
}

func (s *Server) listProjects(_ http.ResponseWriter, r *http.Request) (any, error) {
	list, err := s.projects.List(r.Context())
	return map[string]any{"projects": list}, err
}

func (s *Server) getProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.projects.Get(r.Context(), mux.Vars(r)["id"])
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) (any, error) {
	var request projects.CreateRequest
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	settings, err := s.resolveProjectSettings(r.Context(), projects.Settings{}, request.Settings)
	if err != nil {
		return nil, err
	}
	request.Settings = settings
	return s.projects.Create(r.Context(), request)
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) (any, error) {
	var request projects.UpdateRequest
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	project, err := s.projects.Get(r.Context(), mux.Vars(r)["id"])
	if err != nil {
		return nil, err
	}
	settings, err := s.resolveProjectSettings(r.Context(), project.Settings, request.Apply(project.Settings))
	if err != nil {
		return nil, err
	}
	return s.projects.Update(r.Context(), project.ID, settings)
}

func (s *Server) deleteProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := mux.Vars(r)["id"]
	err := s.projects.Delete(r.Context(), id)
	if err == nil {
		s.projectWatchers.end(id)
	}
	return nil, err
}

func (s *Server) setConversationProject(w http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		ProjectID string `json:"projectId"`
	}
	if err := decodeProjectRequest(w, r, &request); err != nil {
		return nil, err
	}
	request.ProjectID = strings.TrimSpace(request.ProjectID)
	if request.ProjectID == "" {
		return nil, projects.Invalidf("projectId is required")
	}
	return request, s.projects.Assign(r.Context(), mux.Vars(r)["id"], request.ProjectID)
}

func (s *Server) removeConversationProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.projects.Assign(r.Context(), mux.Vars(r)["id"], "")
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

// projectAccess returns the project whose data a conversation shares, if any, and
// a grant for its panels when the runner has the tools. A subagent gets no panels.
func (s *Server) projectAccess(ctx context.Context, req chat.ChatRequest, conversationID string, runner runnerregistry.Runner) (projectID string, panels *protocol.ProjectGrant, err error) {
	if s.projects == nil {
		return "", nil, nil
	}
	projectID, _, err = s.projects.Membership(ctx, conversationID)
	if err != nil || projectID == "" || !runner.Projects {
		return projectID, nil, err
	}
	parentID := req.ParentConversationID
	if parentID == "" && s.conversationService != nil {
		record, err := s.conversationService.GetConversation(ctx, conversationID)
		switch {
		case err == nil:
			parentID = convtypes.ParentConversationIDFromMetadata(record.Metadata)
		case !errors.Is(err, convtypes.ErrConversationNotFound):
			return "", nil, err
		}
	}
	if parentID == "" {
		panels = &protocol.ProjectGrant{ID: projectID}
	}
	return projectID, panels, nil
}

// resolveProjectSettings validates changed settings and returns the folder as
// the runner reports it, so it matches the folder that conversations record.
func (s *Server) resolveProjectSettings(ctx context.Context, current, next projects.Settings) (projects.Settings, error) {
	next.EnvironmentProfile = chat.NormalizeEnvironmentProfile(next.EnvironmentProfile)
	if strings.TrimSpace(next.RunnerID) == "" && strings.TrimSpace(next.CWD+next.EnvironmentProfile) != "" {
		next.RunnerID = s.EmbeddedRunnerStatus().RunnerID
	}
	next, err := next.Normalize()
	if err != nil {
		return next, projects.Invalidf("%v", err)
	}
	// A project can still be renamed while its runner is offline or removed.
	if next.RunnerID == "" || next.RunnerID == current.RunnerID && next.CWD == current.CWD {
		return next, nil
	}
	runner, found := s.runnerRegistry.Runner(next.RunnerID)
	switch {
	case !found:
		return next, projects.Invalidf("runner %q was not found", next.RunnerID)
	case next.CWD == "":
		return next, nil
	case !runner.Connected && !path.IsAbs(next.CWD):
		return next, projects.Invalidf("the runner is offline; use an absolute path for the folder")
	case !runner.Connected:
		next.CWD = path.Clean(next.CWD)
		return next, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	params := protocol.WorkspaceCWDHintsParams{CWD: next.CWD, EnvironmentProfile: next.EnvironmentProfile}
	var folder protocol.WorkspaceCWDHintsResult
	if err := s.runnerRegistry.CallRunner(ctx, runner.ID, runner.Generation, protocol.MethodWorkspaceCWDHints, params, &folder); err != nil {
		return next, projects.Invalidf("could not use this folder: %v", err)
	}
	next.CWD = folder.BaseDir
	return next, nil
}

// newConversationProject returns the project a new conversation joins and the
// defaults it takes. Both are empty for a saved conversation, which keeps its
// own project and settings.
//
// A child joins its parent's project but takes no defaults from it, because its
// creator chooses where a child works.
func (s *Server) newConversationProject(ctx context.Context, req chat.ChatRequest) (projectID string, defaults projects.Settings, err error) {
	if s.projects == nil {
		return "", defaults, nil
	}
	requested := strings.TrimSpace(req.ProjectID)
	current, saved, err := s.projects.Membership(ctx, req.ConversationID)
	if err != nil {
		return "", defaults, err
	}
	if saved {
		if requested != "" && requested != current {
			err = projects.Invalidf("projectId applies only to a new conversation; change the conversation's project instead")
		}
		return "", defaults, err
	}
	if req.ParentConversationID != "" {
		parent, _, err := s.projects.Membership(ctx, req.ParentConversationID)
		if err == nil && requested != "" && requested != parent {
			err = projects.Invalidf("a child conversation uses its parent's project")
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
	project, err := s.projects.Get(ctx, requested)
	return project.ID, project.Settings, err
}

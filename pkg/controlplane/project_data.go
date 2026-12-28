package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
)

const maxProjectDataRequestBytes = 16 << 20

func (s *Server) setupProjectDataRoutes(api *mux.Router) {
	api.HandleFunc("/projects/{id}/data", s.projectHandler(s.describeProjectData)).Methods("GET")
	api.HandleFunc("/projects/{id}/data/apply", s.projectHandler(userRequest(s.applyProjectData))).Methods("POST")
	api.HandleFunc("/projects/{id}/data/delete", s.projectHandler(userRequest(s.deleteProjectItems))).Methods("POST")
	api.HandleFunc("/projects/{id}/data/{collection}", s.projectHandler(s.getProjectItems)).Methods("GET")
	api.HandleFunc("/projects/{id}/data/{collection}", s.projectHandler(s.setCollectionDeleted(true))).Methods("DELETE")
	api.HandleFunc("/projects/{id}/data/{collection}/restore", s.projectHandler(s.setCollectionDeleted(false))).Methods("POST")
	api.HandleFunc("/projects/{id}/changes", s.projectHandler(s.listProjectChanges)).Methods("GET")
	api.HandleFunc("/projects/{id}/changes/{revision}/undo", s.projectHandler(s.undoProjectChange)).Methods("POST")
}

// projectActor names the signed-in user as the author of a change.
func projectActor(r *http.Request) string {
	principal, _ := principalFromContext(r.Context())
	if principal.Name != "" {
		return projects.UserActor(principal.Name)
	}
	return projects.UserActor(principal.Email)
}

func (s *Server) describeProjectData(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.projects.Describe(r.Context(), mux.Vars(r)["id"], projects.DescribeRequest{}, true)
}

func (s *Server) getProjectItems(_ http.ResponseWriter, r *http.Request) (any, error) {
	query := r.URL.Query()
	return s.projects.GetItems(r.Context(), mux.Vars(r)["id"], projects.GetRequest{
		Collection: mux.Vars(r)["collection"],
		IDs:        query["id"],
		History:    query.Get("history") == "true",
	}, 0)
}

func (s *Server) setCollectionDeleted(deleted bool) func(http.ResponseWriter, *http.Request) (any, error) {
	return func(_ http.ResponseWriter, r *http.Request) (any, error) {
		projectID, collection := mux.Vars(r)["id"], mux.Vars(r)["collection"]
		err := s.projects.SetCollectionDeleted(r.Context(), projectID, collection, deleted)
		if err == nil {
			s.projectWatchers.publish(projectID, collection)
		}
		return nil, err
	}
}

func (s *Server) listProjectChanges(_ http.ResponseWriter, r *http.Request) (any, error) {
	changes, err := s.projects.Changes(r.Context(), mux.Vars(r)["id"])
	return map[string]any{"changes": changes}, err
}

func (s *Server) undoProjectChange(_ http.ResponseWriter, r *http.Request) (any, error) {
	revision, err := strconv.ParseInt(mux.Vars(r)["revision"], 10, 64)
	if err != nil {
		return nil, projects.Invalidf("invalid change")
	}
	projectID := mux.Vars(r)["id"]
	result, err := s.projects.Undo(r.Context(), projectID, projectActor(r), revision)
	if err != nil {
		return nil, err
	}
	for _, item := range slices.Concat(result.Restored, result.Deleted) {
		s.projectWatchers.publish(projectID, item.Collection)
	}
	return result, nil
}

func (s *Server) applyProjectData(ctx context.Context, projectID, actor string, request projects.ApplyRequest) (projects.ApplyResult, error) {
	result, err := s.projects.Apply(ctx, projectID, actor, request)
	if err == nil {
		s.projectWatchers.publish(projectID, request.Collection)
	}
	return result, err
}

func (s *Server) deleteProjectItems(ctx context.Context, projectID, actor string, request projects.DeleteRequest) (projects.DeleteResult, error) {
	result, err := s.projects.DeleteItems(ctx, projectID, actor, request)
	if err == nil {
		s.projectWatchers.publish(projectID, request.Collection)
	}
	return result, err
}

// performRequest reads one request, keeping its numbers exactly, and performs it
// for actor. The ID is that of a project, or of the panel that a user has open.
func performRequest[Request, Result any](
	ctx context.Context, id, actor string, body io.Reader,
	perform func(ctx context.Context, id, actor string, request Request) (Result, error),
) (any, error) {
	var request Request
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		return nil, projects.Invalidf("invalid request: %v", err)
	}
	return perform(ctx, id, actor, request)
}

// userRequest performs the requests that a signed-in user sends to a route.
func userRequest[Request, Result any](
	perform func(ctx context.Context, id, actor string, request Request) (Result, error),
) func(http.ResponseWriter, *http.Request) (any, error) {
	return func(w http.ResponseWriter, r *http.Request) (any, error) {
		body := http.MaxBytesReader(w, r.Body, maxProjectDataRequestBytes)
		return performRequest(r.Context(), mux.Vars(r)["id"], projectActor(r), body, perform)
	}
}

// HandleRunnerProjectRequest answers a project tool on a runner. The active
// tool call decides the tool, project and author, so a runner can name none of
// them.
func (s *Server) HandleRunnerProjectRequest(ctx context.Context, identity runnerregistry.UIRequestIdentity, raw json.RawMessage) (any, *protocol.RPCError) {
	var params runnerpayload.ProjectCallParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInvalidParams, Message: "invalid project request"}
	}
	tool, err := s.runnerRegistry.ActiveTool(identity, params.RunID, params.ToolCallID)
	if err != nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeStale, Message: err.Error()}
	}
	if tool.Project == nil || s.projects == nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeUnavailable, Message: "this conversation is not in a project"}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(tool.Context, cancel)()
	reply, err := s.answerProjectTool(ctx, tool, params.Input)
	if err != nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInternal, Message: err.Error()}
	}
	return reply, nil
}

// answerProjectTool performs one project tool call. A refusal is a reply, and
// an error says only what an agent may know.
func (s *Server) answerProjectTool(ctx context.Context, tool runnerregistry.ActiveTool, input json.RawMessage) (tooltypes.ProjectReply, error) {
	result, err := s.callProjectTool(ctx, tool, input)
	if err != nil {
		reply, known := refusedProjectReply(err)
		if !known {
			logger.G(ctx).WithError(err).WithField("tool", tool.Name).Error("project tool failed")
			return tooltypes.ProjectReply{}, errors.New("could not complete the project request")
		}
		return reply, nil
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return tooltypes.ProjectReply{}, errors.New("could not encode the project's answer")
	}
	return tooltypes.ProjectReply{Result: payload}, nil
}

// projectToolServices lets the data tools of one conversation run in the
// daemon. As for a runner, the call decides the tool, project and author.
func (s *Server) projectToolServices(conversationID string, grant *protocol.ProjectGrant) agentenv.ToolServices {
	return func(ctx context.Context, toolName string) context.Context {
		if grant == nil || s.projects == nil {
			return tooltypes.ContextWithProjectCaller(ctx, nil)
		}
		tool := runnerregistry.ActiveTool{Name: toolName, ConversationID: conversationID, Project: grant}
		return tooltypes.ContextWithProjectCaller(ctx, func(ctx context.Context, input json.RawMessage) (tooltypes.ProjectReply, error) {
			return s.answerProjectTool(ctx, tool, input)
		})
	}
}

func (s *Server) callProjectTool(ctx context.Context, tool runnerregistry.ActiveTool, input json.RawMessage) (any, error) {
	projectID, actor, body := tool.Project.ID, projects.ConversationActor(tool.ConversationID), bytes.NewReader(input)
	if strings.HasPrefix(tool.Name, "panel_") && !tool.Project.Panels {
		return nil, projects.Invalidf("%s is not available to this conversation", tool.Name)
	}
	switch tool.Name {
	case tools.PanelGetToolName:
		return performRequest(ctx, projectID, actor, body, s.getPanelForAgent)
	case tools.PanelApplyToolName:
		return performRequest(ctx, projectID, actor, body, s.applyPanelForAgent)
	case tools.ProjectDataDescribeToolName:
		return performRequest(ctx, projectID, actor, body, s.describeForAgent)
	case tools.ProjectDataGetToolName, tools.PanelCheckToolName:
		return performRequest(ctx, projectID, actor, body, s.getItemsForAgent)
	case tools.ProjectDataApplyToolName:
		return performRequest(ctx, projectID, actor, body, s.applyProjectData)
	case tools.ProjectDataDeleteToolName:
		return performRequest(ctx, projectID, actor, body, s.deleteProjectItems)
	}
	return nil, projects.Invalidf("%s cannot use project data", tool.Name)
}

func (s *Server) describeForAgent(ctx context.Context, projectID, _ string, request projects.DescribeRequest) (projects.Description, error) {
	return s.projects.Describe(ctx, projectID, request, false)
}

func (s *Server) getItemsForAgent(ctx context.Context, projectID, _ string, request projects.GetRequest) (projects.GetResult, error) {
	return s.projects.GetItems(ctx, projectID, request, projects.MaxAgentAnswerBytes)
}

// refusedProjectReply explains a refusal to an agent, or reports that err is an
// unexpected failure.
func refusedProjectReply(err error) (reply tooltypes.ProjectReply, known bool) {
	var conflict *projects.ConflictError
	var invalid *projects.InvalidError
	switch {
	case errors.As(err, &conflict):
		reply.Details, _ = json.Marshal(conflict)
	case errors.As(err, &invalid), errors.Is(err, projects.ErrNotFound):
	default:
		return reply, false
	}
	reply.Error = err.Error()
	return reply, true
}

// projectWatchers tell open pages which collections changed. A page then loads
// them again, so missed or repeated notices do no harm.
type projectWatchers struct {
	mu       sync.Mutex
	watchers map[string]map[*projectWatcher]struct{}
}

type projectWatcher struct {
	changed chan struct{}
	pending projectNotice
	ended   bool
}

// projectNotice names what changed since the previous one.
type projectNotice struct {
	Collections []string `json:"collections,omitempty"`
	Panels      bool     `json:"panels,omitempty"`
}

func (w *projectWatchers) watch(projectID string) (*projectWatcher, func()) {
	watcher := &projectWatcher{changed: make(chan struct{}, 1)}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watchers == nil {
		w.watchers = make(map[string]map[*projectWatcher]struct{})
	}
	if w.watchers[projectID] == nil {
		w.watchers[projectID] = make(map[*projectWatcher]struct{})
	}
	w.watchers[projectID][watcher] = struct{}{}
	return watcher, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.watchers[projectID], watcher)
		if len(w.watchers[projectID]) == 0 {
			delete(w.watchers, projectID)
		}
	}
}

func (w *projectWatchers) publish(projectID, collection string) {
	w.update(projectID, func(watcher *projectWatcher) {
		if !slices.Contains(watcher.pending.Collections, collection) {
			watcher.pending.Collections = append(watcher.pending.Collections, collection)
		}
	})
}

func (w *projectWatchers) publishPanels(projectID string) {
	w.update(projectID, func(watcher *projectWatcher) { watcher.pending.Panels = true })
}

// end tells open pages that a project was deleted.
func (w *projectWatchers) end(projectID string) {
	w.update(projectID, func(watcher *projectWatcher) { watcher.ended = true })
}

func (w *projectWatchers) update(projectID string, apply func(*projectWatcher)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for watcher := range w.watchers[projectID] {
		apply(watcher)
		select {
		case watcher.changed <- struct{}{}:
		default:
		}
	}
}

// take returns what a watcher has not been told yet.
func (w *projectWatchers) take(watcher *projectWatcher) (notice projectNotice, ended bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	notice, watcher.pending = watcher.pending, projectNotice{}
	return notice, watcher.ended
}

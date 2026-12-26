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
	api.HandleFunc("/projects/{id}/data/apply", s.projectHandler(s.postProjectData)).Methods("POST")
	api.HandleFunc("/projects/{id}/data/delete", s.projectHandler(s.postProjectDataDelete)).Methods("POST")
	api.HandleFunc("/projects/{id}/data/{collection}", s.projectHandler(s.getProjectItems)).Methods("GET")
	api.HandleFunc("/projects/{id}/data/{collection}", s.projectHandler(s.deleteCollection)).Methods("DELETE")
	api.HandleFunc("/projects/{id}/data/{collection}/restore", s.projectHandler(s.restoreCollection)).Methods("POST")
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

func (s *Server) postProjectData(w http.ResponseWriter, r *http.Request) (any, error) {
	request, err := decodeProjectData[projects.ApplyRequest](http.MaxBytesReader(w, r.Body, maxProjectDataRequestBytes))
	if err != nil {
		return nil, err
	}
	return s.applyProjectData(r.Context(), mux.Vars(r)["id"], projectActor(r), request)
}

func (s *Server) postProjectDataDelete(w http.ResponseWriter, r *http.Request) (any, error) {
	request, err := decodeProjectData[projects.DeleteRequest](http.MaxBytesReader(w, r.Body, maxProjectDataRequestBytes))
	if err != nil {
		return nil, err
	}
	return s.deleteProjectItems(r.Context(), mux.Vars(r)["id"], projectActor(r), request)
}

func (s *Server) deleteCollection(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.setCollectionDeleted(r, true)
}

func (s *Server) restoreCollection(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.setCollectionDeleted(r, false)
}

func (s *Server) setCollectionDeleted(r *http.Request, deleted bool) error {
	projectID, collection := mux.Vars(r)["id"], mux.Vars(r)["collection"]
	err := s.projects.SetCollectionDeleted(r.Context(), projectID, collection, deleted)
	if err == nil {
		s.projectWatchers.publish(projectID, collection)
	}
	return err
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

// decodeProjectData reads one request and keeps its numbers exactly.
func decodeProjectData[T any](body io.Reader) (T, error) {
	var request T
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		return request, projects.Invalidf("invalid request: %v", err)
	}
	return request, nil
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
	result, err := s.callProjectTool(ctx, tool, params.Input)
	if err != nil {
		reply, known := refusedProjectReply(err)
		if !known {
			logger.G(ctx).WithError(err).WithField("tool", tool.Name).Error("project tool failed")
			return nil, &protocol.RPCError{Code: protocol.ErrorCodeInternal, Message: "could not complete the project request"}
		}
		return reply, nil
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return nil, &protocol.RPCError{Code: protocol.ErrorCodeInternal, Message: "could not encode the project's answer"}
	}
	return tooltypes.ProjectReply{Result: payload}, nil
}

func (s *Server) callProjectTool(ctx context.Context, tool runnerregistry.ActiveTool, input json.RawMessage) (any, error) {
	projectID, actor := tool.Project.ID, projects.ConversationActor(tool.ConversationID)
	if strings.HasPrefix(tool.Name, "panel_") && !tool.Project.Panels {
		return nil, projects.Invalidf("%s is not available to this conversation", tool.Name)
	}
	switch tool.Name {
	case tools.PanelGetToolName:
		request, err := decodeProjectData[projects.PanelGetRequest](bytes.NewReader(input))
		if err != nil {
			return nil, err
		}
		return s.getPanelForAgent(ctx, projectID, request)
	case tools.PanelApplyToolName:
		request, err := decodeProjectData[projects.PanelApplyRequest](bytes.NewReader(input))
		if err != nil {
			return nil, err
		}
		return s.applyPanelForAgent(ctx, projectID, actor, request)
	case tools.ProjectDataDescribeToolName:
		request, err := decodeProjectData[projects.DescribeRequest](bytes.NewReader(input))
		if err != nil {
			return nil, err
		}
		return s.projects.Describe(ctx, projectID, request, false)
	case tools.ProjectDataGetToolName, tools.PanelCheckToolName:
		request, err := decodeProjectData[projects.GetRequest](bytes.NewReader(input))
		if err != nil {
			return nil, err
		}
		return s.projects.GetItems(ctx, projectID, request, projects.MaxAgentAnswerBytes)
	case tools.ProjectDataApplyToolName:
		request, err := decodeProjectData[projects.ApplyRequest](bytes.NewReader(input))
		if err != nil {
			return nil, err
		}
		return s.applyProjectData(ctx, projectID, actor, request)
	case tools.ProjectDataDeleteToolName:
		request, err := decodeProjectData[projects.DeleteRequest](bytes.NewReader(input))
		if err != nil {
			return nil, err
		}
		return s.deleteProjectItems(ctx, projectID, actor, request)
	}
	return nil, projects.Invalidf("%s cannot use project data", tool.Name)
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
	mu      sync.Mutex
	pending projectNotice
	ended   bool
	changed chan struct{}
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
		watcher.mu.Lock()
		apply(watcher)
		watcher.mu.Unlock()
		select {
		case watcher.changed <- struct{}{}:
		default:
		}
	}
}

func (w *projectWatcher) take() (notice projectNotice, ended bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	notice, w.pending = w.pending, projectNotice{}
	return notice, w.ended
}

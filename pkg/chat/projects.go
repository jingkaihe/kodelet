package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/pkg/errors"
)

// ListProjects returns every project ordered by name.
func (r *Client) ListProjects(ctx context.Context) ([]projects.Project, error) {
	var result struct {
		Projects []projects.Project `json:"projects"`
	}
	err := r.conversationAPIRequest(ctx, http.MethodGet, []string{"api", "projects"}, nil, &result)
	return result.Projects, err
}

// CreateProject creates a project.
func (r *Client) CreateProject(ctx context.Context, request projects.CreateRequest) (projects.Project, error) {
	return r.saveProject(ctx, http.MethodPost, []string{"api", "projects"}, request)
}

// UpdateProject changes the settings that request names.
func (r *Client) UpdateProject(ctx context.Context, id string, request projects.UpdateRequest) (projects.Project, error) {
	return r.saveProject(ctx, http.MethodPatch, []string{"api", "projects", id}, request)
}

func (r *Client) saveProject(ctx context.Context, method string, path []string, request any) (projects.Project, error) {
	var project projects.Project
	body, err := json.Marshal(request)
	if err != nil {
		return project, errors.Wrap(err, "failed to encode the project")
	}
	err = r.conversationAPIBodyRequest(ctx, method, path, nil, bytes.NewReader(body), &project)
	return project, err
}

// DeleteProject deletes a project and keeps its conversations.
func (r *Client) DeleteProject(ctx context.Context, id string) error {
	return r.conversationAPIRequest(ctx, http.MethodDelete, []string{"api", "projects", id}, nil, nil)
}

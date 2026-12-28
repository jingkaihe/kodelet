package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
)

// ListWebPlugins is the administrator's inventory, including disabled plugins.
func (r *Client) ListWebPlugins(ctx context.Context) ([]webplugins.Installation, error) {
	var result struct {
		Plugins []webplugins.Installation `json:"plugins"`
	}
	path := []string{"api", "admin", "web-plugins"}
	err := r.conversationAPIRequest(ctx, http.MethodGet, path, nil, &result)
	return result.Plugins, err
}

func (r *Client) InstallWebPlugin(ctx context.Context, request webplugins.InstallRequest) (webplugins.Installation, error) {
	var result webplugins.Installation
	body, err := json.Marshal(request)
	if err != nil {
		return result, errors.Wrap(err, "failed to encode web plugin")
	}
	path := []string{"api", "admin", "web-plugins"}
	err = r.conversationAPIBodyRequest(ctx, http.MethodPost, path, nil, bytes.NewReader(body), &result)
	return result, err
}

// UninstallWebPlugin removes a plugin, and with purge also its service's data.
func (r *Client) UninstallWebPlugin(ctx context.Context, name string, purge bool) (webplugins.Removal, error) {
	var result webplugins.Removal
	if err := webplugins.ValidateName(name); err != nil {
		return result, err
	}
	body, err := json.Marshal(webplugins.UninstallRequest{Purge: purge})
	if err != nil {
		return result, errors.Wrap(err, "failed to encode web plugin uninstall")
	}
	path := []string{"api", "admin", "web-plugins", name, "uninstall"}
	err = r.conversationAPIBodyRequest(ctx, http.MethodPost, path, nil, bytes.NewReader(body), &result)
	return result, err
}

func (r *Client) DisableWebPlugin(ctx context.Context, name string) error {
	if err := webplugins.ValidateName(name); err != nil {
		return err
	}
	path := []string{"api", "admin", "web-plugins", name, "disable"}
	return r.conversationAPIBodyRequest(ctx, http.MethodPost, path, nil, bytes.NewBufferString("{}"), nil)
}

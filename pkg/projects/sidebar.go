package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pkg/errors"
)

const (
	maxSidebarRows  = 8
	maxSidebarLabel = 80
)

// SidebarSection is the preview of a saved panel in the project's sidebar.
type SidebarSection struct {
	PanelID    string       `json:"panelId"`
	PanelName  string       `json:"panelName"`
	Title      string       `json:"title"`
	Collection string       `json:"collection"`
	Rows       []SidebarRow `json:"rows"`
}

// SidebarRow identifies an item without exposing the rest of its data.
type SidebarRow struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Sidebar resolves saved sections in panel order against the project's live
// data. Neither the panel documents nor the runner are needed.
func (s *Store) Sidebar(ctx context.Context, projectID string) ([]SidebarSection, error) {
	list, err := s.ListPanels(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sections := []SidebarSection{}
	for _, panel := range list {
		spec := panel.Sidebar
		if spec == nil {
			continue
		}
		items, err := s.GetItems(ctx, projectID, GetRequest{
			Collection: spec.Collection, Where: spec.Where, Limit: maxSidebarRows,
		}, 0)
		// Missing or deleted collections leave their sections empty until
		// someone creates or restores them.
		var invalid *InvalidError
		if err != nil && !errors.As(err, &invalid) {
			return nil, err
		}
		rows := make([]SidebarRow, len(items.Items))
		for i, item := range items.Items {
			fields, err := decodeObject(item.Data)
			if err != nil {
				return nil, err
			}
			rows[i] = SidebarRow{ID: item.ID, Label: sidebarLabel(fields[spec.Label], item.ID)}
		}
		sections = append(sections, SidebarSection{
			PanelID: panel.ID, PanelName: panel.Name,
			Title: spec.Title, Collection: spec.Collection, Rows: rows,
		})
	}
	return sections, nil
}

func sidebarLabel(value any, id string) string {
	switch value.(type) {
	case string, json.Number, bool:
		text := strings.Join(strings.Fields(fmt.Sprint(value)), " ")
		if runes := []rune(text); len(runes) > maxSidebarLabel {
			return string(runes[:maxSidebarLabel-1]) + "…"
		}
		if text != "" {
			return text
		}
	}
	return id
}

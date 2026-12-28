package client

import (
	"context"

	"github.com/jingkaihe/kodelet/pkg/projects"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
)

// workspacePanelTemplates lists the panels that a workspace's extensions offer,
// or prepares a copy of one.
func (s *Service) workspacePanelTemplates(ctx context.Context, params runnerpayload.WorkspacePanelTemplatesParams) (result runnerpayload.WorkspacePanelTemplatesResult, err error) {
	if err := params.Validate(); err != nil {
		return result, err
	}
	if err := s.lockSnapshot(ctx); err != nil {
		return result, err
	}
	defer s.unlockSnapshot()
	err = s.probeEnvironmentLocked(ctx, params.CWD, params.Profile, params.EnvironmentProfile, params.Options, false, func(probe environmentProbe) error {
		templates := probe.runtime.PanelTemplates()
		if params.ID == "" {
			result.Templates = tools.DescribeTemplates(templates)
			return nil
		}
		result.Panel = &projects.PanelApplyRequest{}
		return tools.FillFromTemplate(result.Panel, templates, params.ID)
	})
	return result, err
}

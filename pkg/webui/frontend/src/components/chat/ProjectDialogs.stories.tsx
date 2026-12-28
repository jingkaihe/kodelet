import type { Meta, StoryObj } from '@storybook/react-vite';
import { MemoryRouter } from 'react-router';
import { fn, spyOn } from 'storybook/test';
import apiService from '../../services/api';
import {
  sampleConversations,
  samplePanelTemplates,
  sampleProfiles,
  sampleProjectChanges,
  sampleProjectCollections,
  sampleProjectItems,
  sampleProjectPanels,
  sampleProjects,
  sampleRunners,
} from '../../stories/fixtures';
import ProjectDialogs from './ProjectDialogs';

const meta = {
  title: 'Chat/ProjectDialogs',
  component: ProjectDialogs,
  parameters: { layout: 'fullscreen' },
  args: {
    request: { kind: 'create' },
    projects: sampleProjects,
    runners: sampleRunners,
    profiles: sampleProfiles,
    defaultRunnerId: 'runner-laptop',
    panels: sampleProjectPanels,
    onClose: fn(),
    onSaved: fn(async () => undefined),
  },
  beforeEach: () => {
    const mocks = [
      spyOn(apiService, 'getConversations').mockResolvedValue({
        conversations: [],
        hasMore: true,
        total: 2,
        limit: 1,
        offset: 0,
      }),
      spyOn(apiService, 'getCWDHints').mockResolvedValue({ hints: [] }),
      spyOn(apiService, 'createProject').mockResolvedValue(sampleProjects[0]),
      spyOn(apiService, 'updateProject').mockResolvedValue(sampleProjects[0]),
      spyOn(apiService, 'deleteProject').mockRejectedValue(
        new Error(
          'a conversation in this project is running; wait for it to finish or stop it first'
        )
      ),
      spyOn(apiService, 'setConversationProject').mockResolvedValue(undefined),
      spyOn(apiService, 'getProjectCollections').mockResolvedValue(sampleProjectCollections),
      spyOn(apiService, 'getProjectChanges').mockResolvedValue(sampleProjectChanges),
      spyOn(apiService, 'getProjectItems').mockResolvedValue(sampleProjectItems),
      spyOn(apiService, 'getProjectItemHistory').mockResolvedValue([]),
      spyOn(apiService, 'watchProject').mockResolvedValue(undefined),
      spyOn(apiService, 'getPanelTemplates').mockResolvedValue(samplePanelTemplates),
      spyOn(apiService, 'getProjectPanelVersions').mockResolvedValue(
        ['First version.', 'Add due dates.', 'Show who works on what.']
          .map((note, index) => ({
            version: index + 1,
            sites: [],
            note,
            created_by: 'conversation:apple-pay',
            created_at: '2026-12-26T10:00:00Z',
          }))
          .reverse()
      ),
    ];
    return () => {
      for (const mock of mocks) mock.mockRestore();
    };
  },
} satisfies Meta<typeof ProjectDialogs>;

export default meta;

type Story = StoryObj<typeof meta>;

export const NewProject: Story = {};

/** A folder's chats join the project unless the box is cleared. */
export const NewProjectFromFolder: Story = {
  args: {
    request: {
      kind: 'create',
      settings: {
        name: 'plugins',
        runnerId: 'runner-laptop',
        cwd: '/home/jingkaihe/workspace/plugins',
      },
    },
  },
};

export const ProjectSettings: Story = {
  args: { request: { kind: 'settings', project: sampleProjects[0] } },
};

/** Delete fails here, to show how the dialog reports an error. */
export const DeleteProject: Story = {
  args: { request: { kind: 'delete', project: sampleProjects[0] } },
};

const withLinks: Story['decorators'] = [
  (Story) => (
    <MemoryRouter>
      <Story />
    </MemoryRouter>
  ),
];

/** Every agent, panel and user in the project shares this data. */
export const ProjectData: Story = {
  args: { request: { kind: 'data', project: sampleProjects[0] } },
  decorators: withLinks,
};

export const PanelSettings: Story = {
  args: { request: { kind: 'panel', panelId: sampleProjectPanels[0].id } },
  decorators: withLinks,
};

export const AddPanel: Story = {
  args: { request: { kind: 'add-panel', project: sampleProjects[0] } },
};

/** Templates come from the runner, but a file does not need it. */
export const AddPanelWithoutRunner: Story = {
  ...AddPanel,
  beforeEach: () => {
    spyOn(apiService, 'getPanelTemplates').mockRejectedValue(new Error('runner is offline'));
  },
};

export const AddToProject: Story = {
  args: { request: { kind: 'assign', conversation: sampleConversations[2] } },
};

import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn, spyOn } from 'storybook/test';
import apiService from '../../services/api';
import {
  sampleConversations,
  sampleProfiles,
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

export const AddToProject: Story = {
  args: { request: { kind: 'assign', conversation: sampleConversations[2] } },
};

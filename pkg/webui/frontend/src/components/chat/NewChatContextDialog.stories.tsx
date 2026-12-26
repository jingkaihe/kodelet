import type { Meta, StoryObj } from '@storybook/react-vite';
import React from 'react';
import { fn } from 'storybook/test';
import {
  sampleCwdHints,
  sampleProfiles,
  sampleProjects,
  sampleRunners,
} from '../../stories/fixtures';
import NewChatContextDialog from './NewChatContextDialog';

type NewChatContextDialogStoryProps = React.ComponentProps<typeof NewChatContextDialog>;

const InteractiveDialog = (args: NewChatContextDialogStoryProps) => {
  const [profileDraft, setProfileDraft] = React.useState(args.profileDraft);
  const [modelDraft, setModelDraft] = React.useState(args.modelDraft);
  const [reasoningEffortDraft, setReasoningEffortDraft] = React.useState(args.reasoningEffortDraft);
  const [cwdQuery, setCwdQuery] = React.useState(args.cwdQuery);
  const [cwdSuggestionsOpen, setCwdSuggestionsOpen] = React.useState(args.cwdSuggestionsOpen);
  const [runnerIdDraft, setRunnerIdDraft] = React.useState(args.runnerIdDraft);

  return (
    <NewChatContextDialog
      {...args}
      cwdQuery={cwdQuery}
      cwdSuggestionsOpen={cwdSuggestionsOpen}
      profileDraft={profileDraft}
      modelDraft={modelDraft}
      reasoningEffortDraft={reasoningEffortDraft}
      runnerIdDraft={runnerIdDraft}
      onRunnerDraftChange={(runnerId) => {
        setRunnerIdDraft(runnerId);
        args.onRunnerDraftChange(runnerId);
      }}
      onCwdInputBlur={() => {
        setCwdSuggestionsOpen(false);
        args.onCwdInputBlur();
      }}
      onCwdInputChange={(value) => {
        setCwdQuery(value);
        setCwdSuggestionsOpen(value.trim().length > 0);
        args.onCwdInputChange(value);
      }}
      onCwdInputFocus={() => {
        setCwdSuggestionsOpen(args.cwdSuggestions.length > 0);
        args.onCwdInputFocus();
      }}
      onProfileDraftChange={(profileName) => {
        setProfileDraft(profileName);
        args.onProfileDraftChange(profileName);
      }}
      onModelDraftChange={(model) => {
        setModelDraft(model);
        args.onModelDraftChange(model);
      }}
      onReasoningEffortDraftChange={(reasoningEffort) => {
        setReasoningEffortDraft(reasoningEffort);
        args.onReasoningEffortDraftChange(reasoningEffort);
      }}
      onSelectCwdSuggestion={(path) => {
        setCwdQuery(path);
        setCwdSuggestionsOpen(false);
        args.onSelectCwdSuggestion(path);
      }}
    />
  );
};

const meta = {
  title: 'Chat/NewChatContextDialog',
  component: NewChatContextDialog,
  render: (args) => <InteractiveDialog {...args} />,
  parameters: {
    layout: 'fullscreen',
  },
  args: {
    availableProfiles: sampleProfiles,
    cwdQuery: '/home/jingkaihe/workspace/kodelet',
    cwdSuggestionIndex: 0,
    cwdSuggestions: sampleCwdHints,
    cwdSuggestionsOpen: true,
    profileDraft: 'flair',
    modelDraft: 'claude-opus-5',
    modelOptions: ['claude-opus-5', 'claude-sonnet-4-6'],
    reasoningEffortDraft: 'medium',
    reasoningEffortLoading: false,
    reasoningEffortOptions: ['low', 'medium', 'high'],
    runners: [
      {
        id: 'runner-1',
        host: { instanceId: 'host-1', hostname: 'worker', os: 'linux', arch: 'amd64' },
        workspace: { path: '/home/jingkaihe/workspace/kodelet', name: 'kodelet' },
        manifestChanged: false,
        status: 'idle',
        connected: true,
        generation: 1,
      },
    ],
    runnerIdDraft: 'runner-1',
    environmentProfileDraft: '',
    projects: [],
    projectIdDraft: '',
    onCancel: fn(),
    onCommit: fn(),
    onCwdInputBlur: fn(),
    onCwdInputChange: fn(),
    onCwdInputFocus: fn(),
    onCwdInputKeyDown: fn(),
    onProfileDraftChange: fn(),
    onProjectDraftChange: fn(),
    onModelDraftChange: fn(),
    onReasoningEffortDraftChange: fn(),
    onRunnerDraftChange: fn(),
    onEnvironmentProfileDraftChange: fn(),
    onSelectCwdSuggestion: fn(),
  },
} satisfies Meta<typeof NewChatContextDialog>;

export default meta;

type Story = StoryObj<typeof meta>;

export const WithSuggestions: Story = {};

export const Compact: Story = {
  args: {
    cwdQuery: '',
    cwdSuggestions: [],
    cwdSuggestionsOpen: false,
  },
};

/** The project fills in the rest, and each field shows when it differs. */
export const InProject: Story = {
  args: {
    cwdQuery: '/home/jingkaihe/workspace/webshop-checkout',
    cwdSuggestionsOpen: false,
    environmentProfileDraft: 'node',
    profileDraft: 'code-review',
    projectIdDraft: 'project-webshop',
    projects: sampleProjects,
    runnerIdDraft: 'runner-laptop',
    runners: sampleRunners,
  },
};

export const RunnerRequired: Story = {
  args: { runnerIdDraft: '' },
};

export const RunnerAvailability: Story = {
  args: {
    cwdSuggestionsOpen: false,
    runnerIdDraft: 'runner-1',
    runners: [
      meta.args.runners[0],
      {
        ...meta.args.runners[0],
        id: 'runner-gpu',
        displayName: 'GPU workspace for model experiments',
        status: 'busy',
        activeRunIds: ['run-1', 'run-2'],
      },
      {
        ...meta.args.runners[0],
        id: 'runner-busy',
        displayName: 'Build workspace',
        status: 'busy',
      },
      {
        ...meta.args.runners[0],
        id: 'runner-offline',
        displayName: 'Offline workspace',
        connected: false,
        status: 'offline',
      },
    ],
  },
};

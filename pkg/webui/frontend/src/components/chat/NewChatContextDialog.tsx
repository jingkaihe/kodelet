import { ArrowRight } from 'lucide-react';
import React from 'react';
import type { ChatProfileOption, Project, Runner } from '../../types';
import { isRunnerAvailable, runnerOptionLabel } from '../../utils';
import {
  SettingsDialog,
  SettingsSelect,
  SettingsTextField,
  WorkingDirectoryField,
  type WorkingDirectoryFieldProps,
} from './SettingsDialog';

interface NewChatContextDialogProps extends WorkingDirectoryFieldProps {
  availableProfiles: ChatProfileOption[];
  returnFocusRef?: React.RefObject<HTMLElement | null>;
  profileDraft: string;
  modelDraft: string;
  modelOptions: string[];
  reasoningEffortDraft: string;
  reasoningEffortLoading: boolean;
  canCommitPendingSettings?: boolean;
  reasoningEffortOptions: string[];
  settingsError?: string;
  projects?: Project[];
  projectIdDraft?: string;
  runners: Runner[];
  runnerIdDraft: string;
  environmentProfileDraft: string;
  voice?: { value: string; defaultVoice?: string; options: string[] };
  onCancel: () => void;
  onCommit: (voice?: string) => void;
  onProjectDraftChange?: (projectId: string) => void;
  onProfileDraftChange: (profileName: string) => void;
  onModelDraftChange: (model: string) => void;
  onReasoningEffortDraftChange: (reasoningEffort: string) => void;
  onRunnerDraftChange: (runnerId: string) => void;
  onEnvironmentProfileDraftChange: (profileName: string) => void;
}

const changedNote = (projectValue: string | undefined, value: string): string | undefined =>
  projectValue && projectValue !== value.trim() ? 'Changed from the project default' : undefined;

const NewChatContextDialog = React.forwardRef<HTMLDivElement, NewChatContextDialogProps>(
  (
    {
      availableProfiles,
      returnFocusRef,
      profileDraft,
      modelDraft,
      modelOptions,
      reasoningEffortDraft,
      reasoningEffortLoading,
      canCommitPendingSettings,
      reasoningEffortOptions,
      settingsError,
      projects = [],
      projectIdDraft = '',
      runners,
      runnerIdDraft,
      environmentProfileDraft,
      voice,
      onCancel,
      onCommit,
      onProjectDraftChange,
      onProfileDraftChange,
      onModelDraftChange,
      onReasoningEffortDraftChange,
      onRunnerDraftChange,
      onEnvironmentProfileDraftChange,
      ...directory
    },
    ref
  ) => {
    const [voiceDraft, setVoiceDraft] = React.useState<string>();
    const selectedRunner = runners.find((runner) => runner.id === runnerIdDraft);
    const project = projects.find((candidate) => candidate.id === projectIdDraft);
    // The project's folder and runner profile belong to its runner.
    const workspaceProject = project?.runnerId === runnerIdDraft ? project : undefined;

    return (
      <SettingsDialog
        actions={
          <button
            className="new-chat-primary-button"
            disabled={
              !isRunnerAvailable(selectedRunner) ||
              (!canCommitPendingSettings &&
                (reasoningEffortLoading || Boolean(settingsError) || !profileDraft.trim()))
            }
            onClick={() => onCommit(voice ? (voiceDraft ?? voice.value) : undefined)}
            type="button"
          >
            <span>Start</span>
            <ArrowRight aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.9} />
          </button>
        }
        closeLabel="Close new chat dialog"
        initialFocus="#new-chat-cwd"
        onClose={onCancel}
        ref={ref}
        returnFocusRef={returnFocusRef}
        returnFocusSelector="button.composer-inline-context"
        testId="new-chat-dialog"
        title="New chat"
      >
        {settingsError ? (
          <p className="composer-error" role="alert">
            {settingsError}
          </p>
        ) : null}
        <div className="new-chat-dialog-grid">
          {projects.length > 0 && onProjectDraftChange ? (
            <SettingsSelect
              label="Project"
              note={
                project
                  ? 'Fills in the settings below. Changes apply only to this chat.'
                  : undefined
              }
              onChange={onProjectDraftChange}
              options={[
                { value: '', label: 'No project' },
                ...projects.map(({ id, name }) => ({ value: id, label: name })),
              ]}
              testId="new-chat-project-select"
              value={project ? projectIdDraft : ''}
              wide
            />
          ) : null}
          <SettingsSelect
            label="Profile"
            testId="new-chat-profile-select"
            placeholder="Select a profile"
            disabled={availableProfiles.length === 0}
            note={changedNote(project?.profile, profileDraft)}
            onChange={onProfileDraftChange}
            value={profileDraft}
            options={availableProfiles.map((profile) => ({
              value: profile.name,
              label: profile.name,
            }))}
          />
          <SettingsSelect
            label="Reasoning effort"
            testId="new-chat-reasoning-effort-select"
            busy={reasoningEffortLoading}
            disabled={reasoningEffortLoading || reasoningEffortOptions.length <= 1}
            onChange={onReasoningEffortDraftChange}
            value={reasoningEffortDraft}
            options={reasoningEffortOptions.map((effort) => ({ value: effort, label: effort }))}
          />
          <SettingsSelect
            label="Model"
            testId="new-chat-model-select"
            placeholder="Profile default"
            busy={reasoningEffortLoading}
            disabled={reasoningEffortLoading || modelOptions.length <= 1}
            onChange={onModelDraftChange}
            value={modelDraft}
            wide
            options={[...modelOptions]
              .sort((a, b) => {
                if (a === b) return 0;
                if (a === modelDraft) return -1;
                if (b === modelDraft) return 1;
                return b.localeCompare(a, 'en', { numeric: true });
              })
              .map((model) => ({ value: model, label: model }))}
          />
          {voice ? (
            <SettingsSelect
              label="Voice"
              testId="new-chat-voice-select"
              value={voiceDraft ?? voice.value}
              onChange={setVoiceDraft}
              disabled={voice.options.length <= 1}
              wide
              options={voice.options.map((name) => ({
                value: name,
                label: `${name[0].toUpperCase()}${name.slice(1)}${name === voice.defaultVoice ? ' (default)' : ''}`,
              }))}
            />
          ) : null}
          <SettingsSelect
            label="Environment"
            testId="new-chat-runner-select"
            note={changedNote(project?.runnerId, runnerIdDraft)}
            onChange={onRunnerDraftChange}
            value={runnerIdDraft}
            wide
            options={[
              { value: '', label: 'Select a workspace runner', disabled: true },
              ...runners.map((runner) => ({
                value: runner.id,
                label: runnerOptionLabel(runner),
                disabled: !isRunnerAvailable(runner),
              })),
            ]}
          />

          {selectedRunner ? (
            <>
              <SettingsTextField
                label="Runner profile"
                note={
                  changedNote(workspaceProject?.environmentProfile, environmentProfileDraft) ??
                  'Optional runner-local environment profile; locked when the chat starts.'
                }
                onChange={onEnvironmentProfileDraftChange}
                placeholder="default"
                testId="new-chat-environment-profile-input"
                value={environmentProfileDraft}
              />
              <WorkingDirectoryField
                {...directory}
                note={
                  changedNote(workspaceProject?.cwd, directory.cwdQuery) ??
                  `Optional. Defaults to the runner workspace. Relative paths and ~ are resolved on the runner host.${selectedRunner.manifestChanged ? ' Runner manifest changed.' : ''}`
                }
                placeholder={selectedRunner.workspace.path}
              />
            </>
          ) : (
            <output className="new-chat-field new-chat-field-wide new-chat-workspace-card">
              <span className="new-chat-field-label">Workspace runner required</span>
              <span className="new-chat-recent-workspace-parent">
                The control-plane workspace is disabled. Select an available workspace runner to
                start this chat.
              </span>
            </output>
          )}
        </div>
      </SettingsDialog>
    );
  }
);

NewChatContextDialog.displayName = 'NewChatContextDialog';

export default NewChatContextDialog;

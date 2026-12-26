import React from 'react';
import { useCWDSuggestions } from '../../features/chat/useCWDSuggestions';
import apiService from '../../services/api';
import {
  type ChatProfileOption,
  type Conversation,
  NO_PROJECT_FILTER,
  type Project,
  type ProjectSettings,
  type Runner,
} from '../../types';
import { cn, runnerOptionLabel, showToast } from '../../utils';
import {
  SettingsDialog,
  SettingsSelect,
  SettingsTextField,
  WorkingDirectoryField,
} from './SettingsDialog';

export type ProjectDialogRequest =
  | { kind: 'create'; settings?: Partial<ProjectSettings> }
  | { kind: 'settings'; project: Project }
  | { kind: 'delete'; project: Project }
  | { kind: 'assign'; conversation: Conversation };

interface ProjectDialogsProps {
  request: ProjectDialogRequest;
  projects: Project[];
  runners: Runner[];
  profiles: ChatProfileOption[];
  /** Preselected for a project that is not created from a folder. */
  defaultRunnerId?: string;
  onClose: () => void;
  /** Reloads the sidebar after a change. */
  onSaved: () => Promise<unknown>;
}

interface ProjectActionDialogProps {
  title: string;
  submitLabel: string;
  success: string;
  initialFocus: string;
  danger?: boolean;
  disabled?: boolean;
  children: React.ReactNode;
  onClose: () => void;
  onSaved: () => Promise<unknown>;
  onSubmit: () => Promise<unknown>;
}

const ProjectActionDialog = ({
  title,
  submitLabel,
  success,
  initialFocus,
  danger,
  disabled,
  children,
  onClose,
  onSaved,
  onSubmit,
}: ProjectActionDialogProps) => {
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState('');

  const submit = async () => {
    setSubmitting(true);
    setError('');
    try {
      await onSubmit();
    } catch (submitError) {
      setError(submitError instanceof Error ? submitError.message : 'Could not save the change');
      setSubmitting(false);
      return;
    }
    showToast(success, 'success');
    onClose();
    void onSaved();
  };

  return (
    <SettingsDialog
      actions={
        <button
          className={cn('new-chat-primary-button', danger && 'is-danger')}
          disabled={disabled || submitting}
          onClick={() => void submit()}
          type="button"
        >
          {submitLabel}
        </button>
      }
      closeLabel="Close dialog"
      initialFocus={initialFocus}
      onClose={onClose}
      returnFocusSelector="[data-testid='sidebar-new-project']"
      testId="project-dialog"
      title={title}
    >
      {error ? (
        <p className="composer-error" role="alert">
          {error}
        </p>
      ) : null}
      {children}
    </SettingsDialog>
  );
};

type DialogProps<Kind extends ProjectDialogRequest['kind']> = Omit<
  ProjectDialogsProps,
  'request'
> & { request: Extract<ProjectDialogRequest, { kind: Kind }> };

/** Counts a folder's chats that a new project could take in. */
const useFolderChatCount = (enabled: boolean, runnerId: string, cwd: string): number => {
  const [count, setCount] = React.useState(0);
  React.useEffect(() => {
    setCount(0);
    if (!enabled || !runnerId || !cwd) return;
    const controller = new AbortController();
    apiService
      .getConversations(
        { cwd, runnerId, projectId: NO_PROJECT_FILTER, limit: 1 },
        controller.signal
      )
      .then((response) => setCount(response.total))
      .catch((error) => {
        if (!controller.signal.aborted) console.error('Failed to count chats in the folder', error);
      });
    return () => controller.abort();
  }, [enabled, runnerId, cwd]);
  return count;
};

const ProjectSettingsDialog = ({
  request,
  runners,
  profiles,
  defaultRunnerId = '',
  onClose,
  onSaved,
}: DialogProps<'create' | 'settings'>) => {
  const project = request.kind === 'settings' ? request.project : undefined;
  const initial: Partial<ProjectSettings> =
    request.kind === 'settings'
      ? request.project
      : (request.settings ?? { runnerId: defaultRunnerId });
  const [name, setName] = React.useState(initial.name ?? '');
  const [runnerId, setRunnerId] = React.useState(initial.runnerId ?? '');
  const [folder, setFolder] = React.useState(initial.cwd ?? '');
  const [profile, setProfile] = React.useState(initial.profile ?? '');
  const [environmentProfile, setEnvironmentProfile] = React.useState(
    initial.environmentProfile ?? ''
  );
  const [includeChats, setIncludeChats] = React.useState(true);
  const noConversation = React.useRef<string | null>(null);
  const cwd = useCWDSuggestions({
    conversationId: null,
    viewedConversationIdRef: noConversation,
    open: true,
    runnerId,
    environmentProfile,
    profile,
    runners,
    onCommit: setFolder,
  });
  const initializeFolder = React.useEffectEvent(() => cwd.reset(folder, folder));
  React.useEffect(() => initializeFolder(), []);
  const existingChats = useFolderChatCount(!project, runnerId, folder);
  const runner = runners.find((candidate) => candidate.id === runnerId);

  const save = () => {
    const settings: ProjectSettings = {
      name: name.trim(),
      runnerId,
      cwd: runnerId ? cwd.query.trim() : '',
      profile,
      environmentProfile: runnerId ? environmentProfile.trim() : '',
    };
    return project
      ? apiService.updateProject(project.id, settings)
      : apiService.createProject({
          ...settings,
          includeFolderConversations: includeChats && existingChats > 0,
        });
  };

  return (
    <ProjectActionDialog
      disabled={!name.trim()}
      initialFocus="#project-name"
      onClose={onClose}
      onSaved={onSaved}
      onSubmit={save}
      submitLabel={project ? 'Save' : 'Create project'}
      success={project ? 'Project saved' : 'Project created'}
      title={project ? 'Project settings' : 'New project'}
    >
      <div className="new-chat-dialog-grid">
        <SettingsTextField
          id="project-name"
          label="Name"
          onChange={setName}
          testId="project-name-input"
          value={name}
        />
        <div className="new-chat-field new-chat-field-wide new-chat-workspace-card">
          <h3 className="m-0 font-mono text-[0.82rem] font-semibold">Defaults for new chats</h3>
          <span className="new-chat-recent-workspace-parent">
            {project
              ? 'Existing chats keep the settings they started with.'
              : 'You can choose something else when you start a chat.'}
          </span>
        </div>
        <SettingsSelect
          label="Environment"
          onChange={(nextRunnerId) => {
            setRunnerId(nextRunnerId);
            // Folders and runner profiles belong to a runner.
            setFolder('');
            setEnvironmentProfile('');
            cwd.reset('', '');
          }}
          options={[
            { value: '', label: 'No default' },
            ...runners.map((candidate) => ({
              value: candidate.id,
              label: runnerOptionLabel(candidate),
            })),
          ]}
          testId="project-runner-select"
          value={runnerId}
          wide
        />
        {runnerId ? (
          <>
            <WorkingDirectoryField
              {...cwd.props}
              note="Optional. Relative paths and ~ are resolved on the runner host."
              placeholder={runner?.workspace.path ?? ''}
            />
            <SettingsTextField
              label="Runner profile"
              note="Optional runner-local environment profile."
              onChange={setEnvironmentProfile}
              placeholder="default"
              testId="project-environment-profile-input"
              value={environmentProfile}
            />
          </>
        ) : null}
        <SettingsSelect
          label="Profile"
          onChange={setProfile}
          options={[
            { value: '', label: 'No default' },
            ...Array.from(
              new Set([...profiles.map((option) => option.name), profile].filter(Boolean)),
              (option) => ({ value: option, label: option })
            ),
          ]}
          testId="project-profile-select"
          value={profile}
          wide
        />
        {existingChats > 0 ? (
          <label className="new-chat-field-wide flex min-h-11 cursor-pointer items-center gap-3 text-[0.76rem]">
            <input
              checked={includeChats}
              className="h-4 w-4 accent-[var(--kodelet-link)]"
              onChange={(event) => setIncludeChats(event.target.checked)}
              type="checkbox"
            />
            Add the {existingChats === 1 ? 'existing chat' : `${existingChats} existing chats`} from
            this folder
          </label>
        ) : null}
      </div>
    </ProjectActionDialog>
  );
};

const DeleteProjectDialog = ({ request: { project }, onClose, onSaved }: DialogProps<'delete'>) => (
  <ProjectActionDialog
    danger
    initialFocus=".new-chat-secondary-button"
    onClose={onClose}
    onSaved={onSaved}
    onSubmit={() => apiService.deleteProject(project.id)}
    submitLabel="Delete project"
    success="Project deleted"
    title={`Delete ${project.name}?`}
  >
    <p className="m-0 text-[0.8rem] leading-6">
      This removes the project and its settings. Its chats are kept, outside any project.
    </p>
  </ProjectActionDialog>
);

const ConversationProjectDialog = ({
  request: { conversation },
  projects,
  onClose,
  onSaved,
}: DialogProps<'assign'>) => {
  const current = projects.find((project) => project.id === conversation.projectId);
  const [projectId, setProjectId] = React.useState(current?.id ?? '');

  return (
    <ProjectActionDialog
      disabled={projectId === (current?.id ?? '')}
      initialFocus=".new-chat-select-trigger"
      onClose={onClose}
      onSaved={onSaved}
      onSubmit={() => apiService.setConversationProject(conversation.id, projectId || null)}
      submitLabel={current ? 'Save' : 'Add to project'}
      success={projectId ? 'Chat added to the project' : 'Chat removed from the project'}
      title={current ? 'Change project' : 'Add to project'}
    >
      <div className="new-chat-dialog-grid">
        <SettingsSelect
          label="Project"
          note="The chat keeps its environment, folder and profile."
          onChange={setProjectId}
          options={[
            { value: '', label: 'No project' },
            ...projects.map((project) => ({ value: project.id, label: project.name })),
          ]}
          testId="conversation-project-select"
          value={projectId}
          wide
        />
      </div>
    </ProjectActionDialog>
  );
};

const ProjectDialogs = ({ request, ...props }: ProjectDialogsProps) => {
  switch (request.kind) {
    case 'delete':
      return <DeleteProjectDialog {...props} request={request} />;
    case 'assign':
      return <ConversationProjectDialog {...props} request={request} />;
    default:
      return <ProjectSettingsDialog {...props} request={request} />;
  }
};

export default ProjectDialogs;

import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type React from 'react';
import { describe, expect, it, vi } from 'vitest';
import { sampleCwdHints, sampleProfiles } from '../../stories/fixtures';
import NewChatContextDialog from './NewChatContextDialog';

const renderDialog = (
  overrides: Partial<React.ComponentProps<typeof NewChatContextDialog>> = {}
) => {
  const props: React.ComponentProps<typeof NewChatContextDialog> = {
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
        workspace: { path: '/workspace/kodelet', name: 'kodelet' },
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
    onCancel: vi.fn(),
    onCommit: vi.fn(),
    onCwdInputBlur: vi.fn(),
    onCwdInputChange: vi.fn(),
    onCwdInputFocus: vi.fn(),
    onCwdInputKeyDown: vi.fn(),
    onProfileDraftChange: vi.fn(),
    onProjectDraftChange: vi.fn(),
    onModelDraftChange: vi.fn(),
    onReasoningEffortDraftChange: vi.fn(),
    onRunnerDraftChange: vi.fn(),
    onEnvironmentProfileDraftChange: vi.fn(),
    onSelectCwdSuggestion: vi.fn(),
    ...overrides,
  };

  const { rerender } = render(<NewChatContextDialog {...props} />);

  return { ...props, rerender };
};

describe('NewChatContextDialog', () => {
  it('presents a labeled modal with the selected runner workspace', () => {
    const props = renderDialog();

    expect(screen.getByRole('dialog', { name: 'New chat' })).toHaveAttribute('aria-modal', 'true');
    expect(screen.getByTestId('cwd-input')).toHaveAttribute('placeholder', '/workspace/kodelet');
    expect(screen.queryByText('Default runner workspace')).not.toBeInTheDocument();
    expect(screen.queryByTestId('recent-workspaces')).not.toBeInTheDocument();
    expect(screen.queryByRole('combobox', { name: 'Voice' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Close new chat dialog' }));
    expect(props.onCancel).toHaveBeenCalledTimes(1);
  });

  it.each([
    'code-review',
    'default',
  ])('emits %s and directory changes without owning page state', (name) => {
    const props = renderDialog({
      availableProfiles: [...sampleProfiles, { name: 'default', scope: 'global' }],
    });

    const profile = screen.getByRole('combobox', { name: 'Profile' });
    // fireEvent does not provide the browser's implicit click-to-focus behavior.
    fireEvent.click(profile);
    expect(profile).toHaveFocus();
    const options = screen.getByRole('listbox', { name: 'Profile' });
    expect(within(options).getAllByRole('option')).toHaveLength(4);
    expect(within(options).getByRole('option', { name: 'flair' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    fireEvent.click(within(options).getByRole('option', { name }));
    fireEvent.click(screen.getByRole('combobox', { name: 'Reasoning effort' }));
    fireEvent.click(screen.getByRole('option', { name: 'high' }));
    fireEvent.change(screen.getByTestId('cwd-input'), {
      target: { value: '/tmp/project' },
    });
    fireEvent.click(screen.getByTestId('cwd-suggestion-1'));

    expect(props.onProfileDraftChange).toHaveBeenCalledWith(name);
    expect(props.onReasoningEffortDraftChange).toHaveBeenCalledWith('high');
    expect(props.onCwdInputChange).toHaveBeenCalledWith('/tmp/project');
    expect(props.onSelectCwdSuggestion).toHaveBeenCalledWith(
      '/home/jingkaihe/workspace/kodelet/pkg/webui/frontend'
    );
  });

  it.each([
    { name: 'empty', availableProfiles: [] },
    { name: 'configured', availableProfiles: sampleProfiles },
  ])('requires a resolved profile with $name options', ({ availableProfiles }) => {
    renderDialog({ profileDraft: '', availableProfiles });

    const profile = screen.getByRole('combobox', { name: 'Profile' });
    expect(profile).toHaveTextContent('Select a profile');
    expect(screen.getByRole('button', { name: 'Start' })).toBeDisabled();
    if (availableProfiles.length === 0) {
      expect(profile).toBeDisabled();
      return;
    }
    fireEvent.click(profile);
    const options = screen.getByRole('listbox', { name: 'Profile' });
    expect(within(options).queryByRole('option', { selected: true })).not.toBeInTheDocument();
    expect(within(options).queryByRole('option', { name: 'default' })).not.toBeInTheDocument();
  });

  it('exposes the directory autocomplete and its active suggestion to assistive technology', () => {
    const props = renderDialog();
    const input = screen.getByRole('combobox', { name: 'Working directory' });
    const suggestions = screen.getByRole('listbox', { name: 'Working directory suggestions' });
    const activeSuggestion = screen.getByTestId('cwd-suggestion-0');

    expect(input).toHaveAttribute('aria-expanded', 'true');
    expect(input).toHaveAttribute('aria-controls', suggestions.id);
    expect(input).toHaveAttribute('aria-activedescendant', activeSuggestion.id);
    expect(activeSuggestion).toHaveAttribute('aria-selected', 'true');
    fireEvent.keyDown(input, { key: 'ArrowDown' });
    expect(props.onCwdInputKeyDown).toHaveBeenCalledTimes(1);
  });

  it('does not reference hidden directory suggestions', () => {
    renderDialog({ cwdSuggestionsOpen: false });
    const input = screen.getByRole('combobox', { name: 'Working directory' });

    expect(input).toHaveAttribute('aria-expanded', 'false');
    expect(input).not.toHaveAttribute('aria-controls');
    expect(input).not.toHaveAttribute('aria-activedescendant');
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
  });

  it.each([
    { directoryTop: 580, panelTop: 100, above: true, maxHeight: 224 },
    { directoryTop: 160, panelTop: 100, above: false, maxHeight: 224 },
    { directoryTop: 520, panelTop: 400, above: true, maxHeight: 112 },
  ])('fits directory suggestions in the visible panel: %j', (placement) => {
    const { rerender, ...props } = renderDialog({ cwdSuggestionsOpen: false });
    const directory = screen
      .getByTestId('cwd-input')
      .closest('.new-chat-field-autocomplete') as HTMLElement;
    const panel = screen.getByTestId('new-chat-context-panel');
    vi.spyOn(directory, 'getBoundingClientRect').mockReturnValue(
      new DOMRect(0, placement.directoryTop, 500, 44)
    );
    vi.spyOn(panel, 'getBoundingClientRect').mockReturnValue(
      new DOMRect(0, placement.panelTop, 500, 640 - placement.panelTop)
    );

    rerender(<NewChatContextDialog {...props} cwdSuggestionsOpen />);

    const suggestions = screen.getByTestId('cwd-suggestions');
    expect(suggestions.classList.contains('is-above')).toBe(placement.above);
    expect(suggestions).toHaveStyle({ maxHeight: `${placement.maxHeight}px` });
    expect(panel.scrollTop).toBe(0);
  });

  it('repositions directory suggestions on modal scroll and viewport resize', () => {
    renderDialog();
    const directory = screen
      .getByTestId('cwd-input')
      .closest('.new-chat-field-autocomplete') as HTMLElement;
    const panel = screen.getByTestId('new-chat-context-panel');
    const bounds = vi
      .spyOn(directory, 'getBoundingClientRect')
      .mockReturnValue(new DOMRect(0, 580, 500, 44));
    vi.spyOn(panel, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 100, 500, 540));
    const suggestions = screen.getByTestId('cwd-suggestions');

    fireEvent.scroll(panel);
    expect(suggestions).toHaveClass('is-above');
    bounds.mockReturnValue(new DOMRect(0, 160, 500, 44));
    fireEvent.scroll(panel);
    expect(suggestions).not.toHaveClass('is-above');

    // A panel extending past the viewport must not provide extra space for the menu.
    vi.spyOn(panel, 'getBoundingClientRect').mockReturnValue(
      new DOMRect(0, 100, 500, window.innerHeight + 200)
    );
    bounds.mockReturnValue(new DOMRect(0, window.innerHeight - 60, 500, 44));
    fireEvent.resize(window);
    expect(suggestions).toHaveClass('is-above');
    expect(suggestions).toHaveStyle({ maxHeight: '224px' });
  });

  it('scrolls only the suggestion list to reveal the keyboard selection', () => {
    const { rerender, ...props } = renderDialog();
    const suggestions = screen.getByTestId('cwd-suggestions');
    const panel = screen.getByTestId('new-chat-context-panel');
    Object.defineProperty(suggestions, 'clientHeight', { value: 80 });
    Object.defineProperties(screen.getByTestId('cwd-suggestion-1'), {
      offsetTop: { value: 80 },
      offsetHeight: { value: 40 },
    });
    panel.scrollTop = 20;

    rerender(<NewChatContextDialog {...props} cwdSuggestionIndex={1} />);
    expect(suggestions.scrollTop).toBe(40);
    expect(panel.scrollTop).toBe(20);

    rerender(<NewChatContextDialog {...props} cwdSuggestionIndex={0} />);
    expect(suggestions.scrollTop).toBe(0);
    expect(panel.scrollTop).toBe(20);

    suggestions.scrollTop = 40;
    rerender(<NewChatContextDialog {...props} />);
    expect(suggestions.scrollTop).toBe(40);
  });

  it('keeps dialog actions external', () => {
    const props = renderDialog({ voice: { value: 'marin', options: ['marin', 'cedar'] } });
    fireEvent.click(screen.getByRole('combobox', { name: 'Voice' }));
    fireEvent.click(screen.getByRole('option', { name: 'Cedar' }));

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(props.onCommit).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));

    expect(props.onCancel).toHaveBeenCalledTimes(1);
    expect(props.onCommit).toHaveBeenCalledExactlyOnceWith('cedar');
  });

  it('prevents starting while reasoning settings are loading', () => {
    renderDialog({ reasoningEffortLoading: true });

    expect(screen.getByLabelText('Model')).toBeDisabled();
    expect(screen.getByLabelText('Reasoning effort')).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Start' })).toBeDisabled();
  });

  it('emits profile-scoped model choices without owning page state', () => {
    const props = renderDialog();

    fireEvent.click(screen.getByRole('combobox', { name: 'Model' }));
    const models = screen.getByRole('listbox', { name: 'Model' });
    expect(within(models).getByRole('option', { name: 'claude-opus-5' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    fireEvent.click(within(models).getByRole('option', { name: 'claude-sonnet-4-6' }));

    expect(props.onModelDraftChange).toHaveBeenCalledWith('claude-sonnet-4-6');
  });

  it('uses the profile default when the server does not advertise model options', () => {
    renderDialog({ modelDraft: '', modelOptions: [] });

    expect(screen.getByLabelText('Model')).toHaveTextContent('Profile default');
    expect(screen.getByLabelText('Model')).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Start' })).toBeEnabled();
  });

  it('keeps the selected model first, then orders model versions descending without mutating props', () => {
    const modelOptions = ['model-2.9', 'model-2', 'model-10', 'model-2.10'];
    const props = renderDialog({ modelDraft: 'model-2', modelOptions });

    fireEvent.click(screen.getByRole('combobox', { name: 'Model' }));
    const models = within(screen.getByRole('listbox', { name: 'Model' }));
    expect(
      models.getAllByRole('option').map((option) => option.getAttribute('data-value'))
    ).toEqual(['model-2', 'model-10', 'model-2.10', 'model-2.9']);
    expect(models.getAllByRole('option')[0]).toHaveAttribute('aria-selected', 'true');
    expect(modelOptions).toEqual(['model-2.9', 'model-2', 'model-10', 'model-2.10']);

    const picker = screen.getByRole('combobox', { name: 'Model' });
    fireEvent.keyDown(picker, { key: 'ArrowDown' });
    fireEvent.keyDown(picker, { key: 'Enter' });
    expect(props.onModelDraftChange).toHaveBeenCalledWith('model-10');
    expect(screen.queryByRole('listbox', { name: 'Model' })).not.toBeInTheDocument();
  });

  it('requires a workspace runner', () => {
    const props = renderDialog({ runnerIdDraft: '' });

    fireEvent.click(screen.getByRole('combobox', { name: 'Environment' }));
    expect(screen.getByRole('option', { name: 'Select a workspace runner' })).toBeDisabled();
    expect(
      screen.queryByRole('option', { name: 'Local control-plane workspace' })
    ).not.toBeInTheDocument();
    expect(screen.queryByTestId('cwd-input')).not.toBeInTheDocument();
    expect(screen.getByText('Workspace runner required')).toBeVisible();
    expect(screen.getByRole('button', { name: 'Start' })).toBeDisabled();
    fireEvent.click(screen.getByRole('option', { name: 'kodelet — worker — idle' }));
    expect(props.onRunnerDraftChange).toHaveBeenCalledWith('runner-1');
  });

  it('selects an available runner and accepts a runner-host cwd', () => {
    const props = renderDialog({
      runners: [
        {
          id: 'runner-1',
          displayName: 'kodelet-gpu',
          host: {
            instanceId: 'host-1',
            hostname: 'worker',
            os: 'linux',
            arch: 'amd64',
          },
          workspace: { path: '/workspace/kodelet', name: 'kodelet' },
          manifestChanged: true,
          status: 'idle',
          connected: true,
          generation: 2,
        },
      ],
      runnerIdDraft: 'runner-1',
      cwdQuery: '',
    });

    expect(screen.getByText(/Runner manifest changed\./)).toBeVisible();
    expect(screen.getByLabelText('Runner profile')).toBeVisible();
    const cwdInput = screen.getByTestId('cwd-input');
    expect(cwdInput).toHaveAttribute('placeholder', '/workspace/kodelet');
    fireEvent.change(cwdInput, { target: { value: '/workspace/other-project' } });
    expect(props.onCwdInputChange).toHaveBeenCalledWith('/workspace/other-project');
    fireEvent.change(screen.getByLabelText('Runner profile'), {
      target: { value: 'gpu' },
    });
    expect(props.onEnvironmentProfileDraftChange).toHaveBeenCalledWith('gpu');
  });

  it('allows busy runners but disables offline runners', () => {
    const props = renderDialog({
      runners: [
        {
          id: 'runner-busy',
          host: {
            instanceId: 'host-1',
            hostname: 'worker',
            os: 'linux',
            arch: 'amd64',
          },
          workspace: { path: '/workspace/busy', name: 'busy' },
          manifestChanged: false,
          status: 'busy',
          connected: true,
          activeRunId: 'run-1',
          activeRunIds: ['run-1', 'run-2'],
          generation: 1,
        },
        {
          id: 'runner-offline',
          host: {
            instanceId: 'host-2',
            hostname: 'worker',
            os: 'linux',
            arch: 'amd64',
          },
          workspace: { path: '/workspace/offline', name: 'offline' },
          manifestChanged: false,
          status: 'offline',
          connected: false,
          generation: 1,
        },
      ],
      runnerIdDraft: 'runner-busy',
    });

    const environment = screen.getByRole('combobox', { name: 'Environment' });
    fireEvent.click(environment);
    expect(screen.getByRole('option', { name: /busy — worker — 2 active/ })).toBeEnabled();
    expect(screen.getByRole('option', { name: /offline — worker — offline/ })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Start' })).toBeEnabled();
    fireEvent.click(screen.getByRole('option', { name: /offline — worker — offline/ }));
    expect(props.onRunnerDraftChange).not.toHaveBeenCalled();
    fireEvent.keyDown(environment, { key: 'End' });
    expect(environment).toHaveAttribute(
      'aria-activedescendant',
      screen.getByRole('option', { name: /busy — worker — 2 active/ }).id
    );
  });

  it('supports keyboard navigation, typeahead, selection, and Escape without changing the draft', async () => {
    const user = userEvent.setup();
    const props = renderDialog({ cwdSuggestionsOpen: false });
    await waitFor(() => expect(screen.getByLabelText('Working directory')).toHaveFocus());
    const profile = screen.getByRole('combobox', { name: 'Profile' });
    profile.focus();
    await user.keyboard('{ArrowDown}');
    const menu = screen.getByRole('listbox', { name: 'Profile' });
    const selected = within(menu).getByRole('option', { name: 'flair' });
    expect(profile).toHaveFocus();
    expect(profile).toHaveAttribute('aria-controls', menu.id);
    expect(profile).toHaveAttribute('aria-activedescendant', selected.id);
    expect(selected).toHaveAttribute('aria-selected', 'true');
    await user.keyboard('{End}');
    const options = within(menu).getAllByRole('option');
    expect(profile).toHaveAttribute('aria-activedescendant', options[options.length - 1].id);
    await user.keyboard('{Home}code{Enter}');
    expect(props.onProfileDraftChange).toHaveBeenCalledWith('code-review');
    expect(profile).toHaveFocus();
    expect(profile).toHaveAttribute('aria-expanded', 'false');
    expect(profile).not.toHaveAttribute('aria-activedescendant');
    expect(profile).not.toHaveAttribute('aria-controls');
    await user.keyboard('{ArrowDown}{ArrowDown}{Escape}');
    expect(props.onProfileDraftChange).toHaveBeenCalledTimes(1);
    expect(props.onCancel).not.toHaveBeenCalled();
    expect(profile).toHaveFocus();
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
  });

  it('focuses the directory at its end and wraps keyboard focus within the dialog', async () => {
    renderDialog({ cwdSuggestionsOpen: false });
    const input = screen.getByRole('combobox', { name: 'Working directory' });
    await waitFor(() => expect(input).toHaveFocus());
    expect(input).toHaveProperty('selectionStart', input.getAttribute('value')?.length);
    expect(input).toHaveProperty('selectionEnd', input.getAttribute('value')?.length);

    const firstButton = screen.getByRole('button', { name: 'Close new chat dialog' });
    const lastButton = screen.getByRole('button', { name: 'Start' });
    firstButton.focus();
    fireEvent.keyDown(firstButton, { key: 'Tab', shiftKey: true });
    expect(lastButton).toHaveFocus();
    fireEvent.keyDown(lastButton, { key: 'Tab' });
    expect(firstButton).toHaveFocus();
  });

  it('dismisses on outside clicks and blur, and commits keyboard selection on Tab', async () => {
    const user = userEvent.setup();
    const props = renderDialog({ cwdSuggestionsOpen: false });
    const profile = screen.getByRole('combobox', { name: 'Profile' });
    await user.click(profile);
    await user.click(screen.getByRole('heading', { name: 'New chat' }));
    expect(profile).toHaveAttribute('aria-expanded', 'false');
    await user.click(profile);
    await user.click(screen.getByRole('combobox', { name: 'Reasoning effort' }));
    expect(screen.queryByRole('listbox', { name: 'Profile' })).not.toBeInTheDocument();
    await user.keyboard('{End}{Tab}');
    expect(props.onReasoningEffortDraftChange).toHaveBeenCalledWith('high');
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Model' })).toHaveFocus();
  });

  it('keeps a single reasoning option disabled and handles an empty runner list', async () => {
    const user = userEvent.setup();
    const props = renderDialog({
      reasoningEffortOptions: ['none'],
      reasoningEffortDraft: 'none',
      runners: [],
      runnerIdDraft: '',
      cwdSuggestionsOpen: false,
    });
    await user.click(screen.getByRole('combobox', { name: 'Reasoning effort' }));
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
    const environment = screen.getByRole('combobox', { name: 'Environment' });
    await user.click(environment);
    await user.keyboard('{ArrowDown}{End}');
    expect(environment).not.toHaveAttribute('aria-activedescendant');
    await user.keyboard('{Enter}');
    expect(props.onRunnerDraftChange).not.toHaveBeenCalled();
  });
});

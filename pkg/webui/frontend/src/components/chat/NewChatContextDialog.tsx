import { ArrowRight, FolderOpen, X } from 'lucide-react';
import React from 'react';
import type { ChatProfileOption, CWDHint, Runner } from '../../types';
import { cn, formatRunnerStatus } from '../../utils';
import ListboxSelect from '../ListboxSelect';

const FOCUSABLE_SELECTOR = [
  'button:not([disabled])',
  '[href]',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  "[contenteditable='true']",
  "[tabindex]:not([tabindex='-1'])",
].join(',');

interface NewChatSelectProps {
  label: string;
  testId: string;
  value: string;
  options: { value: string; label: string; disabled?: boolean }[];
  placeholder?: string;
  disabled?: boolean;
  busy?: boolean;
  wide?: boolean;
  onChange: (value: string) => void;
}

const NewChatSelect = ({
  label,
  testId,
  value,
  options,
  placeholder,
  disabled,
  busy,
  wide,
  onChange,
}: NewChatSelectProps) => {
  const id = React.useId();

  return (
    <div className={cn('new-chat-field new-chat-choice-card', wide && 'new-chat-field-wide')}>
      <label className="new-chat-field-label" htmlFor={id}>
        {label}
      </label>
      <ListboxSelect
        boundarySelector=".new-chat-context-panel"
        busy={busy}
        disabled={disabled}
        id={id}
        label={label}
        onChange={onChange}
        options={options}
        placeholder={placeholder}
        testId={testId}
        value={value}
      />
    </div>
  );
};

interface NewChatContextDialogProps {
  availableProfiles: ChatProfileOption[];
  returnFocusRef?: React.RefObject<HTMLElement | null>;
  cwdQuery: string;
  cwdSuggestionIndex: number;
  cwdSuggestions: CWDHint[];
  cwdSuggestionsOpen: boolean;
  profileDraft: string;
  modelDraft: string;
  modelOptions: string[];
  reasoningEffortDraft: string;
  reasoningEffortLoading: boolean;
  canCommitPendingSettings?: boolean;
  reasoningEffortOptions: string[];
  settingsError?: string;
  runners: Runner[];
  runnerIdDraft: string;
  environmentProfileDraft: string;
  voice?: { value: string; defaultVoice?: string; options: string[] };
  onCancel: () => void;
  onCommit: (voice?: string) => void;
  onCwdInputBlur: () => void;
  onCwdInputChange: (value: string) => void;
  onCwdInputFocus: () => void;
  onCwdInputKeyDown: (event: React.KeyboardEvent<HTMLInputElement>) => void;
  onProfileDraftChange: (profileName: string) => void;
  onModelDraftChange: (model: string) => void;
  onReasoningEffortDraftChange: (reasoningEffort: string) => void;
  onRunnerDraftChange: (runnerId: string) => void;
  onEnvironmentProfileDraftChange: (profileName: string) => void;
  onSelectCwdSuggestion: (path: string) => void;
}

const NewChatContextDialog = React.forwardRef<HTMLDivElement, NewChatContextDialogProps>(
  (
    {
      availableProfiles,
      returnFocusRef,
      cwdQuery,
      cwdSuggestionIndex,
      cwdSuggestions,
      cwdSuggestionsOpen,
      profileDraft,
      modelDraft,
      modelOptions,
      reasoningEffortDraft,
      reasoningEffortLoading,
      canCommitPendingSettings,
      reasoningEffortOptions,
      settingsError,
      runners,
      runnerIdDraft,
      environmentProfileDraft,
      voice,
      onCancel,
      onCommit,
      onCwdInputBlur,
      onCwdInputChange,
      onCwdInputFocus,
      onCwdInputKeyDown,
      onProfileDraftChange,
      onModelDraftChange,
      onReasoningEffortDraftChange,
      onRunnerDraftChange,
      onEnvironmentProfileDraftChange,
      onSelectCwdSuggestion,
    },
    ref
  ) => {
    const dialogRef = React.useRef<HTMLDivElement | null>(null);
    const [voiceDraft, setVoiceDraft] = React.useState<string>();
    const directoryRef = React.useRef<HTMLDivElement | null>(null);
    const suggestionsRef = React.useRef<HTMLDivElement | null>(null);
    const [suggestionsPlacement, setSuggestionsPlacement] = React.useState({
      above: false,
      maxHeight: 224,
    });
    const suggestionsOpen = cwdSuggestionsOpen && cwdSuggestions.length > 0;
    const onDismiss = React.useEffectEvent(onCancel);
    const setDialogRef = React.useCallback(
      (element: HTMLDivElement | null) => {
        dialogRef.current = element;
        if (typeof ref === 'function') return ref(element);
        if (ref) ref.current = element;
      },
      [ref]
    );

    React.useEffect(() => {
      const previousFocus =
        document.activeElement instanceof HTMLElement ? document.activeElement : null;
      const returnFocus = returnFocusRef?.current || previousFocus;
      const focusInput = window.setTimeout(() => {
        const input = dialogRef.current?.querySelector<HTMLInputElement>('#new-chat-cwd');
        if (!input) return;
        input.focus();
        input.setSelectionRange(input.value.length, input.value.length);
      }, 0);

      const handlePointerDown = (event: MouseEvent) => {
        const dialog = dialogRef.current;
        if (!dialog) return;
        const eventPath = typeof event.composedPath === 'function' ? event.composedPath() : [];
        if (eventPath.includes(dialog) || dialog.contains(event.target as Node | null)) return;
        onDismiss();
      };
      const handleKeyDown = (event: KeyboardEvent) => {
        if (event.key === 'Escape') {
          // An expanded select or directory list gets the first Escape; the next dismisses the dialog.
          if (
            event.target instanceof Element &&
            event.target.closest(
              '.new-chat-select-trigger[aria-expanded="true"], #new-chat-cwd[aria-expanded="true"]'
            )
          )
            return;
          event.preventDefault();
          event.stopPropagation();
          onDismiss();
          return;
        }
        const dialog = dialogRef.current;
        if (event.key !== 'Tab' || !dialog) return;
        const focusableElements = Array.from(
          dialog.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)
        ).filter((element) => !element.hasAttribute('disabled'));
        if (focusableElements.length === 0) {
          event.preventDefault();
          dialog.focus();
          return;
        }
        const firstElement = focusableElements[0];
        const lastElement = focusableElements[focusableElements.length - 1];
        if (event.shiftKey && document.activeElement === firstElement) {
          event.preventDefault();
          lastElement.focus();
        } else if (!event.shiftKey && document.activeElement === lastElement) {
          event.preventDefault();
          firstElement.focus();
        }
      };

      window.addEventListener('mousedown', handlePointerDown);
      window.addEventListener('keydown', handleKeyDown, true);
      return () => {
        window.clearTimeout(focusInput);
        window.removeEventListener('mousedown', handlePointerDown);
        window.removeEventListener('keydown', handleKeyDown, true);
        window.setTimeout(() => {
          if (returnFocus?.isConnected) {
            returnFocus.focus();
            return;
          }
          document.querySelector<HTMLElement>('button.composer-inline-context')?.focus();
        }, 0);
      };
    }, [returnFocusRef]);

    React.useLayoutEffect(() => {
      if (!suggestionsOpen) return;
      // Match the selects: fit inside the visible panel rather than extending its scroll area.
      const positionSuggestions = () => {
        const directory = directoryRef.current?.getBoundingClientRect();
        const panel = directoryRef.current
          ?.closest('.new-chat-context-panel')
          ?.getBoundingClientRect();
        if (!directory || !panel) return;
        const below = Math.min(panel.bottom, window.innerHeight) - directory.bottom - 8;
        const above = directory.top - Math.max(panel.top, 0) - 8;
        const placeAbove = below < 224 && above > below;
        setSuggestionsPlacement({
          above: placeAbove,
          maxHeight: Math.max(0, Math.min(224, placeAbove ? above : below)),
        });
      };
      positionSuggestions();
      window.addEventListener('resize', positionSuggestions);
      window.addEventListener('scroll', positionSuggestions, true);
      return () => {
        window.removeEventListener('resize', positionSuggestions);
        window.removeEventListener('scroll', positionSuggestions, true);
      };
    }, [suggestionsOpen]);

    // biome-ignore lint/correctness/useExhaustiveDependencies: Option and height changes alter the rendered list geometry.
    React.useLayoutEffect(() => {
      if (!suggestionsOpen) return;
      const suggestions = suggestionsRef.current;
      const activeSuggestion = suggestions?.children[cwdSuggestionIndex] as HTMLElement | undefined;
      if (!suggestions || !activeSuggestion) return;
      // Scroll only the list, never the containing modal, when navigating with the keyboard.
      const top = activeSuggestion.offsetTop;
      const bottom = top + activeSuggestion.offsetHeight;
      if (top < suggestions.scrollTop) suggestions.scrollTop = top;
      else if (bottom > suggestions.scrollTop + suggestions.clientHeight) {
        suggestions.scrollTop = bottom - suggestions.clientHeight;
      }
    }, [cwdSuggestionIndex, cwdSuggestions, suggestionsOpen, suggestionsPlacement.maxHeight]);

    const selectedRunner = runners.find((runner) => runner.id === runnerIdDraft);
    const selectedRunnerAvailable = Boolean(
      runnerIdDraft &&
        selectedRunner?.connected &&
        (selectedRunner.status === 'idle' || selectedRunner.status === 'busy')
    );
    const directorySuggestions = suggestionsOpen ? (
      <div
        aria-label="Working directory suggestions"
        className={cn(
          'composer-cwd-suggestions composer-cwd-suggestions-inline',
          suggestionsPlacement.above && 'is-above'
        )}
        data-testid="cwd-suggestions"
        id="new-chat-cwd-suggestions"
        ref={suggestionsRef}
        role="listbox"
        style={{ maxHeight: suggestionsPlacement.maxHeight }}
      >
        {cwdSuggestions.map((suggestion, index) => (
          <button
            aria-selected={index === cwdSuggestionIndex}
            className={cn('composer-cwd-suggestion', index === cwdSuggestionIndex && 'is-active')}
            data-testid={`cwd-suggestion-${index}`}
            id={`new-chat-cwd-suggestion-${index}`}
            key={suggestion.path}
            onClick={() => onSelectCwdSuggestion(suggestion.path)}
            onMouseDown={(event) => event.preventDefault()}
            role="option"
            type="button"
          >
            <span className="composer-cwd-suggestion-path">{suggestion.path}</span>
          </button>
        ))}
      </div>
    ) : null;
    return (
      <div className="new-chat-dialog-backdrop new-chat-context-backdrop">
        <div
          aria-labelledby="new-chat-dialog-title"
          aria-modal="true"
          className="new-chat-dialog new-chat-context-dialog surface-panel"
          data-testid="new-chat-dialog"
          ref={setDialogRef}
          role="dialog"
        >
          <header className="new-chat-context-header">
            <h2 className="new-chat-context-title" id="new-chat-dialog-title">
              New chat
            </h2>
            <button
              aria-label="Close new chat dialog"
              className="new-chat-context-close"
              onClick={onCancel}
              type="button"
            >
              <X className="h-4 w-4" strokeWidth={1.8} />
            </button>
          </header>

          <div className="new-chat-context-panel" data-testid="new-chat-context-panel">
            {settingsError ? (
              <p className="composer-error" role="alert">
                {settingsError}
              </p>
            ) : null}
            <div className="new-chat-dialog-grid">
              <NewChatSelect
                label="Profile"
                testId="new-chat-profile-select"
                placeholder="Select a profile"
                disabled={availableProfiles.length === 0}
                onChange={onProfileDraftChange}
                value={profileDraft}
                options={availableProfiles.map((profile) => ({
                  value: profile.name,
                  label: profile.name,
                }))}
              />
              <NewChatSelect
                label="Reasoning effort"
                testId="new-chat-reasoning-effort-select"
                busy={reasoningEffortLoading}
                disabled={reasoningEffortLoading || reasoningEffortOptions.length <= 1}
                onChange={onReasoningEffortDraftChange}
                value={reasoningEffortDraft}
                options={reasoningEffortOptions.map((effort) => ({ value: effort, label: effort }))}
              />
              <NewChatSelect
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
                <NewChatSelect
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
              <NewChatSelect
                label="Environment"
                testId="new-chat-runner-select"
                onChange={onRunnerDraftChange}
                value={runnerIdDraft}
                wide
                options={[
                  { value: '', label: 'Select a workspace runner', disabled: true },
                  ...runners.map((runner) => ({
                    value: runner.id,
                    label: `${runner.displayName || runner.workspace.name || runner.id} — ${runner.host.hostname} — ${formatRunnerStatus(runner)}`,
                    disabled: !(
                      runner.connected &&
                      (runner.status === 'idle' || runner.status === 'busy')
                    ),
                  })),
                ]}
              />

              {selectedRunner ? (
                <>
                  <label className="new-chat-field new-chat-field-wide new-chat-choice-card">
                    <span className="new-chat-field-label">Runner profile</span>
                    <input
                      aria-label="Runner profile"
                      autoCapitalize="off"
                      autoComplete="off"
                      autoCorrect="off"
                      className="new-chat-field-control new-chat-field-control-mono"
                      data-testid="new-chat-environment-profile-input"
                      onChange={(event) => onEnvironmentProfileDraftChange(event.target.value)}
                      placeholder="default"
                      spellCheck={false}
                      type="text"
                      value={environmentProfileDraft}
                    />
                    <span className="new-chat-recent-workspace-parent">
                      Optional runner-local environment profile; locked when the chat starts.
                    </span>
                  </label>
                  <div className="new-chat-field new-chat-field-wide new-chat-workspace-card">
                    <label className="new-chat-field-label" htmlFor="new-chat-cwd">
                      Working directory
                    </label>
                    <div className="new-chat-field-autocomplete" ref={directoryRef}>
                      <div className="new-chat-directory-shell">
                        <FolderOpen
                          aria-hidden="true"
                          className="new-chat-directory-icon"
                          strokeWidth={1.6}
                        />
                        <input
                          aria-activedescendant={
                            directorySuggestions && cwdSuggestions[cwdSuggestionIndex]
                              ? `new-chat-cwd-suggestion-${cwdSuggestionIndex}`
                              : undefined
                          }
                          aria-autocomplete="list"
                          aria-controls={
                            directorySuggestions ? 'new-chat-cwd-suggestions' : undefined
                          }
                          aria-expanded={cwdSuggestionsOpen && cwdSuggestions.length > 0}
                          aria-label="Working directory"
                          autoCapitalize="off"
                          autoComplete="off"
                          autoCorrect="off"
                          className="new-chat-field-control new-chat-field-control-mono new-chat-directory-control"
                          data-testid="cwd-input"
                          id="new-chat-cwd"
                          onBlur={onCwdInputBlur}
                          onChange={(event) => onCwdInputChange(event.target.value)}
                          onFocus={onCwdInputFocus}
                          onKeyDown={onCwdInputKeyDown}
                          placeholder={selectedRunner.workspace.path}
                          role="combobox"
                          spellCheck={false}
                          type="text"
                          value={cwdQuery}
                        />
                      </div>
                      {directorySuggestions}
                    </div>
                    <span className="new-chat-recent-workspace-parent">
                      Optional. Defaults to the runner workspace. Relative paths and ~ are resolved
                      on the runner host.
                      {selectedRunner.manifestChanged ? ' Runner manifest changed.' : ''}
                    </span>
                  </div>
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
          </div>

          <div className="new-chat-dialog-actions new-chat-context-actions">
            <div className="new-chat-context-action-buttons">
              <button className="new-chat-secondary-button" onClick={onCancel} type="button">
                Cancel
              </button>
              <button
                className="new-chat-primary-button"
                disabled={
                  !selectedRunnerAvailable ||
                  (!canCommitPendingSettings &&
                    (reasoningEffortLoading || Boolean(settingsError) || !profileDraft.trim()))
                }
                onClick={() => onCommit(voice ? (voiceDraft ?? voice.value) : undefined)}
                type="button"
              >
                <span>Start</span>
                <ArrowRight aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.9} />
              </button>
            </div>
          </div>
        </div>
      </div>
    );
  }
);

NewChatContextDialog.displayName = 'NewChatContextDialog';

export default NewChatContextDialog;

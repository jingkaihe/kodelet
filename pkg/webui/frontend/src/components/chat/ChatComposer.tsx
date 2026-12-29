import {
  ArrowUp,
  AudioLines,
  Check,
  ChevronDown,
  Mic,
  MicOff,
  Paperclip,
  PhoneOff,
  Play,
  RotateCw,
  Search,
  Settings,
  Sparkles,
  Square,
  SquareTerminal,
  WandSparkles,
  X,
} from 'lucide-react';
import React from 'react';
import { type useDictation, useMicrophoneUse } from '../../features/chat/useDictation';
import type { useRealtime } from '../../features/chat/useRealtime';
import { WebSlot } from '../../plugins/WebPlugins';
import type {
  PendingImageAttachment,
  SessionSettings,
  SlashCommandOption,
  Usage,
} from '../../types';
import { cn } from '../../utils';
import ListboxSelect, { type ListboxOption } from '../ListboxSelect';

export interface ComposerQuickPick {
  /** Selected `profile/model` option value; empty when unknown. */
  modelValue: string;
  /** Options labelled `profile/model`, ordered like the TUI picker. */
  modelOptions: ListboxOption[];
  modelOptionsLoading: boolean;
  reasoningEffort: string;
  reasoningEffortOptions: string[];
  onModelChange: (value: string) => void;
  onModelMenuOpen?: () => void;
  onReasoningEffortChange: (value: string) => void;
}

/** A saved conversation's fixed model with its changeable reasoning effort. */
export interface ComposerSavedReasoningEffort {
  modelLabel: string;
  value: string;
  options: string[];
  onChange: (value: string) => void;
}

const composerSelectClassNames = {
  shell: 'composer-select-shell',
  trigger: 'composer-inline-context composer-select-trigger',
  chevron: 'composer-select-chevron',
  chevronIcon: 'h-3 w-3',
  menu: 'new-chat-select-menu composer-select-menu',
  option: 'new-chat-select-option composer-select-option',
};

const commandIcons = new Map([
  ['check', Check],
  ['play', Play],
  ['search', Search],
  ['sparkles', Sparkles],
  ['terminal', SquareTerminal],
  ['wand', WandSparkles],
]);

interface ChatComposerProps {
  addImageDisabled: boolean;
  attachments: PendingImageAttachment[];
  canStop: boolean;
  commandButtons?: Array<{ name: string } & NonNullable<SlashCommandOption['button']>>;
  contextDisabled: boolean;
  contextIsStatic: boolean;
  contextText: string;
  conversationId?: string | null;
  session?: SessionSettings;
  onSessionChange?: (settings: SessionSettings | null) => void;
  usage?: Usage;
  dragActive: boolean;
  draft: string;
  editorRef?: React.RefObject<HTMLTextAreaElement | null>;
  dictation?: ReturnType<typeof useDictation>;
  realtime?: ReturnType<typeof useRealtime>;
  placeholder: string;
  quickPick?: ComposerQuickPick;
  savedReasoningEffort?: ComposerSavedReasoningEffort;
  showStop: boolean;
  slashCommandIndex: number;
  slashCommandSuggestions: SlashCommandOption[];
  slashCommandSuggestionsOpen: boolean;
  slashUsageHint: string;
  stopActionLabel: string;
  streamError: string | null;
  workspaceNotice?: string | null;
  submitActionLabel: string;
  submitDisabled: boolean;
  textareaDisabled: boolean;
  onAttachImages: (files: File[]) => void | Promise<void>;
  onContextOpen: () => void;
  onDragLeave: (event: React.DragEvent<HTMLDivElement>) => void;
  onDragOver: (event: React.DragEvent<HTMLDivElement>) => void;
  onDrop: (event: React.DragEvent<HTMLDivElement>) => void;
  onDraftChange: (value: string) => void;
  onDraftKeyDown: (event: React.KeyboardEvent<HTMLTextAreaElement>) => void;
  onPaste: (event: React.ClipboardEvent<HTMLTextAreaElement>) => void;
  onReload?: () => void;
  onRunCommand?: (command: string) => void;
  onRemoveAttachment: (attachmentId: string) => void;
  onSelectSlashCommand: (commandName: string) => void;
  onStop: () => void;
  onSubmit: () => void | Promise<void>;
}

const ChatComposer: React.FC<ChatComposerProps> = ({
  addImageDisabled,
  attachments,
  canStop,
  commandButtons,
  contextDisabled,
  contextIsStatic,
  contextText,
  conversationId,
  session,
  onSessionChange,
  usage,
  dragActive,
  draft,
  editorRef,
  dictation,
  realtime,
  placeholder,
  quickPick,
  savedReasoningEffort,
  showStop,
  slashCommandIndex,
  slashCommandSuggestions,
  slashCommandSuggestionsOpen,
  slashUsageHint,
  stopActionLabel,
  streamError,
  workspaceNotice,
  submitActionLabel,
  submitDisabled,
  textareaDisabled,
  onAttachImages,
  onContextOpen,
  onDragLeave,
  onDragOver,
  onDrop,
  onDraftChange,
  onDraftKeyDown,
  onPaste,
  onReload,
  onRunCommand,
  onRemoveAttachment,
  onSelectSlashCommand,
  onStop,
  onSubmit,
}) => {
  const fileInputRef = React.useRef<HTMLInputElement | null>(null);
  const controlGridRef = React.useRef<HTMLDivElement | null>(null);
  const reasoningEffortSelect = (
    value: string,
    options: string[],
    onChange: (value: string) => void
  ) => (
    <ListboxSelect
      classNames={composerSelectClassNames}
      disabled={contextDisabled}
      label="Reasoning effort quick pick"
      onChange={onChange}
      options={options.map((effort) => ({ value: effort, label: effort }))}
      renderValue={(selected) => (
        <span className="composer-inline-context-value">{selected?.label ?? value}</span>
      )}
      testId="composer-reasoning-effort-select"
      value={value}
    />
  );
  const localTextareaRef = React.useRef<HTMLTextAreaElement | null>(null);
  const textareaRef = editorRef ?? localTextareaRef;
  const [multiline, setMultiline] = React.useState(() => draft.includes('\n'));
  const microphone = useMicrophoneUse(); // A plugin can be using it too.

  // biome-ignore lint/correctness/useExhaustiveDependencies(contextText): Context text changes the available editor width and must trigger layout measurement.
  // biome-ignore lint/correctness/useExhaustiveDependencies(placeholder): The empty editor must resize when its placeholder changes or wraps.
  // biome-ignore lint/correctness/useExhaustiveDependencies(showStop): Showing the stop control changes the available editor width and must trigger layout measurement.
  // biome-ignore lint/correctness/useExhaustiveDependencies(dictation?.enabled): Discovering the microphone control changes the available editor width.
  // biome-ignore lint/correctness/useExhaustiveDependencies(realtime?.enabled): Discovering the call control changes the available editor width.
  const syncEditorLayout = React.useCallback(() => {
    const controlGrid = controlGridRef.current;
    const editor = textareaRef.current;
    if (!controlGrid || !editor) {
      return;
    }

    if (!draft) {
      // Start empty drafts from the CSS baseline, not the previous draft's scroll box.
      // Otherwise the fit shortcut can preserve an oversized editor after submission.
      controlGrid.classList.remove('is-multiline');
      editor.style.height = '';
      editor.style.overflowY = '';
      editor.scrollTop = 0;
    }

    const hasExplicitLineBreak = draft.includes('\n');
    const singleLineDraftStillFits =
      !hasExplicitLineBreak &&
      !controlGrid.classList.contains('is-multiline') &&
      editor.clientHeight > 0 &&
      editor.scrollHeight <= editor.clientHeight + 1;
    if (singleLineDraftStillFits) {
      setMultiline(false);
      return;
    }

    controlGrid.classList.remove('is-multiline');

    editor.style.height = '0px';
    const singleLineStyles = window.getComputedStyle(editor);
    const singleLineMinHeight = Number.parseFloat(singleLineStyles.minHeight);
    const measuredSingleLineHeight = editor.scrollHeight;
    const hasLayoutMetrics =
      Number.isFinite(singleLineMinHeight) &&
      singleLineMinHeight > 0 &&
      measuredSingleLineHeight > 0;
    const nextMultiline =
      hasExplicitLineBreak ||
      (hasLayoutMetrics && measuredSingleLineHeight > singleLineMinHeight + 1);

    controlGrid.classList.toggle('is-multiline', nextMultiline);
    editor.style.height = '0px';
    const finalStyles = window.getComputedStyle(editor);
    const minHeight = Number.parseFloat(finalStyles.minHeight);
    const maxHeight = Number.parseFloat(finalStyles.maxHeight);
    const naturalHeight = editor.scrollHeight;

    if (Number.isFinite(minHeight) && minHeight > 0 && naturalHeight > 0) {
      const constrainedMaxHeight =
        Number.isFinite(maxHeight) && maxHeight > 0 ? maxHeight : Number.POSITIVE_INFINITY;
      const nextHeight = Math.min(Math.max(naturalHeight, minHeight), constrainedMaxHeight);
      editor.style.height = `${nextHeight}px`;
      editor.style.overflowY = naturalHeight > constrainedMaxHeight ? 'auto' : 'hidden';
    } else {
      editor.style.height = '';
      editor.style.overflowY = '';
    }

    setMultiline((currentValue) => (currentValue === nextMultiline ? currentValue : nextMultiline));
  }, [
    contextText,
    draft,
    placeholder,
    showStop,
    textareaRef,
    dictation?.enabled,
    realtime?.enabled,
  ]);

  React.useLayoutEffect(() => {
    syncEditorLayout();
  }, [syncEditorLayout]);

  React.useEffect(() => {
    const controlGrid = controlGridRef.current;
    let observedWidth = controlGrid?.getBoundingClientRect().width ?? 0;
    const resizeObserver =
      typeof ResizeObserver !== 'undefined' && controlGrid
        ? new ResizeObserver(([entry]) => {
            const nextWidth = entry?.contentRect.width ?? 0;
            if (Math.abs(nextWidth - observedWidth) < 0.5) {
              return;
            }
            observedWidth = nextWidth;
            syncEditorLayout();
          })
        : null;

    if (controlGrid && resizeObserver) {
      resizeObserver.observe(controlGrid);
    }
    window.addEventListener('resize', syncEditorLayout);
    window.visualViewport?.addEventListener('resize', syncEditorLayout);

    return () => {
      resizeObserver?.disconnect();
      window.removeEventListener('resize', syncEditorLayout);
      window.visualViewport?.removeEventListener('resize', syncEditorLayout);
    };
  }, [syncEditorLayout]);

  const handleFileInputChange = async (event: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(event.target.files || []);
    await onAttachImages(files);
    event.target.value = '';
  };

  return (
    <div className="composer-dock sticky bottom-0 z-10 shrink-0 py-2.5 pb-[calc(0.55rem+env(safe-area-inset-bottom))] md:py-3 lg:pb-[calc(1.25rem+env(safe-area-inset-bottom))]">
      <div className="mx-auto w-full max-w-5xl px-3 sm:px-4 md:px-8">
        {realtime?.error ? (
          <div className="composer-error flex items-center justify-between gap-3" role="alert">
            <span>{realtime.error}</span>
            <button
              aria-label="Dismiss call message"
              className="shrink-0 rounded p-1 hover:bg-kodelet-dark/10"
              onClick={realtime.dismissError}
              type="button"
            >
              <X aria-hidden="true" className="h-4 w-4" />
            </button>
          </div>
        ) : null}
        {realtime?.busy ? (
          <fieldset
            className="mb-2 flex items-center gap-3 rounded border border-kodelet-dark/15 px-3 py-2 text-sm"
            aria-label="Call controls"
          >
            <span aria-live="polite" className="mr-auto">
              {realtime.phase === 'connecting'
                ? 'Connecting…'
                : realtime.muted
                  ? 'Microphone muted'
                  : 'Connected'}
            </span>
            <button
              aria-label={realtime.muted ? 'Unmute microphone' : 'Mute microphone'}
              aria-pressed={realtime.muted}
              className="panel-action-button"
              disabled={realtime.phase !== 'connected'}
              onClick={realtime.toggleMute}
              type="button"
            >
              {realtime.muted ? (
                <MicOff aria-hidden="true" className="h-4 w-4" />
              ) : (
                <Mic aria-hidden="true" className="h-4 w-4" />
              )}
              {realtime.muted ? 'Unmute' : 'Mute'}
            </button>
            <button
              aria-label="End call"
              className="panel-action-button"
              onClick={realtime.end}
              type="button"
            >
              <PhoneOff aria-hidden="true" className="h-4 w-4" /> End
            </button>
          </fieldset>
        ) : null}
        {dictation?.error && !dictation.busy ? (
          <div className="composer-error flex items-center justify-between gap-3" role="alert">
            <span className="min-w-0">{dictation.error}</span>
            <button
              aria-label="Dismiss dictation message"
              className="shrink-0 rounded p-1 hover:bg-kodelet-dark/10"
              onClick={dictation.dismissError}
              type="button"
            >
              <X aria-hidden="true" className="h-4 w-4" />
            </button>
          </div>
        ) : null}
        {streamError || workspaceNotice ? (
          <div
            className="composer-error flex items-center justify-between gap-3"
            role={streamError ? 'alert' : undefined}
          >
            <span className="min-w-0">{streamError || workspaceNotice}</span>
            {onReload ? (
              <button
                className="panel-action-button panel-action-button-reload shrink-0"
                onClick={onReload}
                type="button"
              >
                <RotateCw aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.9} />
                Reload
              </button>
            ) : null}
          </div>
        ) : null}

        {commandButtons?.length && onRunCommand ? (
          <fieldset
            className="mb-1.5 flex min-w-0 items-center gap-1.5 overflow-x-auto"
            aria-label="Extension commands"
          >
            {commandButtons.map(({ name, title, icon }) => {
              const Icon = commandIcons.get(icon ?? '') ?? SquareTerminal;
              return (
                <button
                  key={name}
                  type="button"
                  title={`/${name}`}
                  disabled={textareaDisabled || dictation?.busy || realtime?.busy}
                  className="inline-flex max-w-56 shrink-0 items-center gap-1.5 rounded-md border border-[var(--sidebar-stroke-strong)] bg-[var(--kodelet-surface)] px-2.5 py-1.5 font-heading text-xs text-[var(--kodelet-dark)] hover:text-[var(--kodelet-link)] disabled:opacity-50"
                  onClick={() => onRunCommand(name)}
                >
                  <Icon aria-hidden="true" size={14} strokeWidth={1.8} />
                  <span className="truncate">{title}</span>
                </button>
              );
            })}
          </fieldset>
        ) : null}

        {/* biome-ignore lint/a11y/noStaticElementInteractions: Drag and drop supplements the keyboard-accessible Add image button and file input. */}
        <div
          className={cn('composer-surface w-full p-2', dragActive && 'is-drag-active')}
          onDragLeave={onDragLeave}
          onDragOver={onDragOver}
          onDrop={onDrop}
        >
          <input
            accept="image/png,image/jpeg,image/gif,image/webp"
            className="hidden"
            data-testid="composer-image-input"
            multiple
            onChange={handleFileInputChange}
            ref={fileInputRef}
            type="file"
          />

          {session?.instructions && (
            <details key={conversationId} className="composer-instructions mb-1 px-2 text-sm">
              <summary className="cursor-pointer">Conversation instructions</summary>
              <div className="max-h-36 overflow-y-auto whitespace-pre-wrap break-words py-2">
                {session.instructions}
              </div>
            </details>
          )}
          {attachments.length > 0 ? (
            <div className="mb-2.5 flex flex-wrap gap-2.5 px-2.5 pt-1.5">
              {attachments.map((attachment) => (
                <div
                  key={attachment.id}
                  className="relative overflow-hidden rounded-xs border border-kodelet-dark/10 bg-kodelet-light/80 p-2"
                >
                  <img
                    alt={attachment.name}
                    className="h-20 w-20 object-cover"
                    src={attachment.previewUrl}
                  />
                  <button
                    aria-label={`Remove ${attachment.name}`}
                    className="composer-attachment-remove"
                    onClick={() => onRemoveAttachment(attachment.id)}
                    type="button"
                  >
                    <X aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={2} />
                  </button>
                </div>
              ))}
            </div>
          ) : null}

          {slashCommandSuggestionsOpen && !dictation?.busy ? (
            <div className="composer-slash-suggestions" data-testid="slash-command-suggestions">
              {slashCommandSuggestions.map((command, index) => (
                <button
                  key={command.name}
                  className={cn(
                    'composer-slash-suggestion',
                    slashCommandIndex >= 0 && index === slashCommandIndex && 'is-active'
                  )}
                  onClick={() => onSelectSlashCommand(command.name)}
                  onMouseDown={(event) => event.preventDefault()}
                  type="button"
                >
                  <span className="composer-slash-suggestion-command">/{command.name}</span>
                  <span className="composer-slash-suggestion-description">
                    {command.description}
                  </span>
                  {command.hint ? (
                    <span className="composer-slash-suggestion-hint">{command.hint}</span>
                  ) : null}
                </button>
              ))}
            </div>
          ) : null}

          {slashUsageHint ? (
            <div className="composer-slash-usage-hint" data-testid="composer-slash-usage-hint">
              <span className="composer-slash-usage-label">hint</span>
              <code>{slashUsageHint}</code>
            </div>
          ) : null}

          <div
            className={cn('composer-control-grid', multiline && 'is-multiline')}
            ref={controlGridRef}
          >
            <textarea
              className="composer-editor"
              data-testid="composer-textarea"
              disabled={textareaDisabled}
              onChange={(event) => onDraftChange(event.target.value)}
              onKeyDown={onDraftKeyDown}
              onPaste={onPaste}
              placeholder={placeholder}
              readOnly={dictation?.busy}
              ref={textareaRef}
              rows={1}
              value={draft}
            />

            <WebSlot
              name="composer.footer"
              data={{
                conversationId: conversationId ?? null,
                session,
                draft,
                attachments: attachments.length,
                context: contextText,
                contextTokens: usage?.currentContextWindow,
                maxContextTokens: usage?.maxContextWindow,
                streaming: showStop,
                canStop: showStop && canStop,
                canSubmit: !submitDisabled,
                submitLabel: submitActionLabel,
              }}
              actions={{
                setDraft: onDraftChange,
                setSession: onSessionChange,
                focus: () => textareaRef.current?.focus(),
                submit: () => {
                  if (!submitDisabled) void onSubmit();
                },
                stop: () => {
                  if (showStop && canStop) onStop();
                },
              }}
            >
              <div className="composer-leading-actions">
                {dictation?.enabled ? (
                  <button
                    aria-haspopup="dialog"
                    aria-keyshortcuts="Alt+Shift+V"
                    aria-label="Dictate text"
                    className="composer-icon-button"
                    disabled={textareaDisabled || microphone !== null}
                    onClick={dictation.start}
                    onMouseDown={(event) => event.preventDefault()}
                    title={
                      microphone === 'call'
                        ? 'End the call before dictating.'
                        : dictation.reason || 'Dictate text (Alt/⌥+Shift+V)'
                    }
                    type="button"
                  >
                    <Mic aria-hidden="true" className="h-4 w-4" />
                  </button>
                ) : null}
                {realtime?.enabled ? (
                  <button
                    aria-label="Talk"
                    aria-keyshortcuts="Alt+Shift+R"
                    className="composer-icon-button"
                    disabled={microphone !== null || Boolean(realtime.blockedReason)}
                    onClick={() => {
                      void realtime.start();
                    }}
                    onMouseDown={(event) => event.preventDefault()}
                    title={
                      microphone === 'dictation'
                        ? 'Finish dictation before starting a call.'
                        : realtime.reason || 'Chat to Kodelet (Alt/⌥+Shift+R or /talk)'
                    }
                    type="button"
                  >
                    <AudioLines aria-hidden="true" className="h-4 w-4" />
                  </button>
                ) : null}
                <button
                  aria-label="Add image"
                  className="composer-icon-button"
                  disabled={addImageDisabled}
                  onClick={() => fileInputRef.current?.click()}
                  title="Add image"
                  type="button"
                >
                  <Paperclip
                    aria-hidden="true"
                    className="composer-attachment-icon"
                    strokeWidth={1.9}
                  />
                </button>
              </div>

              <div className="composer-footer-divider" />

              <div className="composer-context-cluster">
                {contextIsStatic && savedReasoningEffort ? (
                  <div
                    className="composer-quick-pick"
                    data-testid="composer-saved-context"
                    title={contextText}
                  >
                    {savedReasoningEffort.modelLabel ? (
                      <>
                        <div
                          className="composer-inline-context is-static"
                          data-testid="composer-inline-context"
                        >
                          <span className="composer-inline-context-value">
                            {savedReasoningEffort.modelLabel}
                          </span>
                        </div>
                        <span aria-hidden="true" className="composer-quick-pick-separator">
                          {' · '}
                        </span>
                      </>
                    ) : null}
                    {reasoningEffortSelect(
                      savedReasoningEffort.value,
                      savedReasoningEffort.options,
                      savedReasoningEffort.onChange
                    )}
                  </div>
                ) : contextIsStatic ? (
                  <div
                    className="composer-inline-context is-static"
                    data-testid="composer-inline-context"
                  >
                    <span className="composer-inline-context-value" title={contextText}>
                      {contextText}
                    </span>
                  </div>
                ) : quickPick ? (
                  <div
                    className="composer-quick-pick"
                    data-testid="composer-quick-pick"
                    title={contextText}
                  >
                    <ListboxSelect
                      busy={quickPick.modelOptionsLoading}
                      classNames={composerSelectClassNames}
                      disabled={contextDisabled}
                      label="Model quick pick"
                      onChange={quickPick.onModelChange}
                      onOpen={quickPick.onModelMenuOpen}
                      options={
                        quickPick.modelOptions.length > 0
                          ? quickPick.modelOptions
                          : [
                              {
                                value: '',
                                label: quickPick.modelOptionsLoading
                                  ? 'Loading models…'
                                  : 'No models available',
                                disabled: true,
                              },
                            ]
                      }
                      renderValue={(selected) => (
                        <span
                          className="composer-inline-context-value"
                          title={selected?.label ?? quickPick.modelValue}
                        >
                          {selected?.label ?? quickPick.modelValue}
                        </span>
                      )}
                      testId="composer-model-select"
                      value={quickPick.modelValue}
                    />
                    <span aria-hidden="true" className="composer-quick-pick-separator">
                      {' · '}
                    </span>
                    {reasoningEffortSelect(
                      quickPick.reasoningEffort,
                      quickPick.reasoningEffortOptions,
                      quickPick.onReasoningEffortChange
                    )}
                    <button
                      aria-haspopup="dialog"
                      aria-label="Model settings"
                      className="composer-inline-context composer-quick-pick-settings"
                      data-testid="composer-context-button"
                      disabled={contextDisabled}
                      onClick={onContextOpen}
                      title="Model settings"
                      type="button"
                    >
                      <Settings aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.7} />
                    </button>
                  </div>
                ) : (
                  <button
                    aria-haspopup="dialog"
                    aria-label={`Model settings: ${contextText}`}
                    className="composer-inline-context"
                    data-testid="composer-context-button"
                    disabled={contextDisabled}
                    onClick={onContextOpen}
                    type="button"
                  >
                    <span className="composer-inline-context-value" title={contextText}>
                      {contextText}
                    </span>
                    <ChevronDown
                      aria-hidden="true"
                      className="ml-1 h-3 w-3 shrink-0"
                      strokeWidth={1.6}
                    />
                  </button>
                )}
              </div>

              <div className="composer-status-actions">
                {showStop ? (
                  <button
                    aria-label={stopActionLabel}
                    className="composer-action-icon-button composer-action-icon-button-stop"
                    disabled={!canStop}
                    onClick={onStop}
                    title={stopActionLabel}
                    type="button"
                  >
                    <Square
                      aria-hidden="true"
                      className="composer-action-stop-icon"
                      fill="currentColor"
                      strokeWidth={0}
                    />
                  </button>
                ) : null}

                <button
                  className="composer-action-icon-button composer-action-icon-button-submit"
                  aria-label={submitActionLabel}
                  disabled={submitDisabled}
                  onClick={() => void onSubmit()}
                  title={`${submitActionLabel} (Shift+Enter)`}
                  type="button"
                >
                  <ArrowUp
                    aria-hidden="true"
                    className="composer-action-submit-icon"
                    strokeWidth={3}
                  />
                </button>
              </div>
            </WebSlot>
          </div>
        </div>
      </div>
    </div>
  );
};

export default ChatComposer;

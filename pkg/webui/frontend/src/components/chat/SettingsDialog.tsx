import { FolderOpen, X } from 'lucide-react';
import React from 'react';
import { trapTabFocus } from '../../features/chat/useDialogFocus';
import type { CWDHint } from '../../types';
import { cn } from '../../utils';
import ListboxSelect, { type ListboxOption } from '../ListboxSelect';

/** The dialog and fields shared by new chat and project settings. */

interface SettingsDialogProps {
  title: string;
  testId: string;
  closeLabel?: string;
  /** What went wrong, above everything else in the dialog. */
  error?: string | null;
  /** Selector for the control that takes focus when the dialog opens. */
  initialFocus: string;
  returnFocusRef?: React.RefObject<HTMLElement | null>;
  /** Takes focus on close when the opening control is gone. */
  returnFocusSelector: string;
  /** Buttons after Cancel. Without any there is nothing to cancel, only to close. */
  actions?: React.ReactNode;
  dismissLabel?: string;
  children: React.ReactNode;
  onClose: () => void;
}

export const ErrorText = ({ children }: { children: string }) => (
  <p className="composer-error" role="alert">
    {children}
  </p>
);

export const SettingsDialog = ({
  title,
  testId,
  closeLabel = 'Close dialog',
  error,
  initialFocus,
  returnFocusRef,
  returnFocusSelector,
  actions,
  dismissLabel = actions ? 'Cancel' : 'Close',
  children,
  onClose,
}: SettingsDialogProps) => {
  const titleId = React.useId();
  const dialogRef = React.useRef<HTMLDivElement | null>(null);
  const onDismiss = React.useEffectEvent(onClose);

  React.useEffect(() => {
    const previousFocus =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const returnFocus = returnFocusRef?.current || previousFocus;
    const focusInput = window.setTimeout(() => {
      const control = dialogRef.current?.querySelector<HTMLElement>(initialFocus);
      if (!control) return;
      control.focus();
      if (control instanceof HTMLInputElement) {
        control.setSelectionRange(control.value.length, control.value.length);
      }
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
      if (event.key === 'Tab' && dialog) trapTabFocus(event, dialog);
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
        document.querySelector<HTMLElement>(returnFocusSelector)?.focus();
      }, 0);
    };
  }, [initialFocus, returnFocusRef, returnFocusSelector]);

  return (
    <div className="new-chat-dialog-backdrop new-chat-context-backdrop">
      <div
        aria-labelledby={titleId}
        aria-modal="true"
        className="new-chat-context-dialog"
        data-testid={testId}
        ref={dialogRef}
        role="dialog"
      >
        <header className="new-chat-context-header">
          <h2 className="new-chat-context-title" id={titleId}>
            {title}
          </h2>
          <button
            aria-label={closeLabel}
            className="new-chat-context-close"
            onClick={onClose}
            type="button"
          >
            <X aria-hidden="true" className="h-4 w-4" strokeWidth={1.8} />
          </button>
        </header>

        <div className="new-chat-context-panel" data-testid="new-chat-context-panel">
          {error ? <ErrorText>{error}</ErrorText> : null}
          {children}
        </div>

        <div className="new-chat-context-actions">
          <div className="new-chat-context-action-buttons">
            <button className="new-chat-secondary-button" onClick={onClose} type="button">
              {dismissLabel}
            </button>
            {actions}
          </div>
        </div>
      </div>
    </div>
  );
};

interface SettingsSelectProps {
  label: string;
  testId: string;
  value: string;
  options: ListboxOption[];
  placeholder?: string;
  disabled?: boolean;
  busy?: boolean;
  wide?: boolean;
  note?: string;
  onChange: (value: string) => void;
}

export const SettingsSelect = ({ label, wide, note, ...select }: SettingsSelectProps) => {
  const id = React.useId();

  return (
    <div className={cn('new-chat-field', wide && 'new-chat-field-wide')}>
      <label className="new-chat-field-label" htmlFor={id}>
        {label}
      </label>
      <ListboxSelect
        id={id}
        label={label}
        scrollContainerSelector=".new-chat-context-panel"
        {...select}
      />
      {note ? <span className="new-chat-recent-workspace-parent">{note}</span> : null}
    </div>
  );
};

interface SettingsTextFieldProps {
  id?: string;
  label: string;
  testId: string;
  value: string;
  placeholder?: string;
  note?: string;
  onChange: (value: string) => void;
}

export const SettingsTextField = ({
  id,
  label,
  testId,
  value,
  placeholder,
  note,
  onChange,
}: SettingsTextFieldProps) => (
  <label className="new-chat-field new-chat-field-wide">
    <span className="new-chat-field-label">{label}</span>
    <input
      aria-label={label}
      autoCapitalize="off"
      autoComplete="off"
      autoCorrect="off"
      className="new-chat-field-control"
      data-testid={testId}
      id={id}
      onChange={(event) => onChange(event.target.value)}
      placeholder={placeholder}
      spellCheck={false}
      type="text"
      value={value}
    />
    {note ? <span className="new-chat-recent-workspace-parent">{note}</span> : null}
  </label>
);

export interface WorkingDirectoryFieldProps {
  cwdQuery: string;
  cwdSuggestionIndex: number;
  cwdSuggestions: CWDHint[];
  cwdSuggestionsOpen: boolean;
  onCwdInputBlur: () => void;
  onCwdInputChange: (value: string) => void;
  onCwdInputFocus: () => void;
  onCwdInputKeyDown: (event: React.KeyboardEvent<HTMLInputElement>) => void;
  onSelectCwdSuggestion: (path: string) => void;
}

export const WorkingDirectoryField = ({
  cwdQuery,
  cwdSuggestionIndex,
  cwdSuggestions,
  cwdSuggestionsOpen,
  onCwdInputBlur,
  onCwdInputChange,
  onCwdInputFocus,
  onCwdInputKeyDown,
  onSelectCwdSuggestion,
  placeholder,
  note,
}: WorkingDirectoryFieldProps & { placeholder: string; note: string }) => {
  const directoryRef = React.useRef<HTMLDivElement | null>(null);
  const suggestionsRef = React.useRef<HTMLDivElement | null>(null);
  const [suggestionsPlacement, setSuggestionsPlacement] = React.useState({
    above: false,
    maxHeight: 224,
  });
  const suggestionsOpen = cwdSuggestionsOpen && cwdSuggestions.length > 0;

  React.useLayoutEffect(() => {
    if (!suggestionsOpen) return;
    // Fit inside the visible panel rather than extending its scroll area.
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

  return (
    <div className="new-chat-field new-chat-field-wide new-chat-workspace-card">
      <label className="new-chat-field-label" htmlFor="new-chat-cwd">
        Working directory
      </label>
      <div className="new-chat-field-autocomplete" ref={directoryRef}>
        <div className="new-chat-directory-shell">
          <FolderOpen aria-hidden="true" className="new-chat-directory-icon" strokeWidth={1.6} />
          <input
            aria-activedescendant={
              suggestionsOpen && cwdSuggestions[cwdSuggestionIndex]
                ? `new-chat-cwd-suggestion-${cwdSuggestionIndex}`
                : undefined
            }
            aria-autocomplete="list"
            aria-controls={suggestionsOpen ? 'new-chat-cwd-suggestions' : undefined}
            aria-expanded={suggestionsOpen}
            aria-label="Working directory"
            autoCapitalize="off"
            autoComplete="off"
            autoCorrect="off"
            className="new-chat-field-control new-chat-directory-control"
            data-testid="cwd-input"
            id="new-chat-cwd"
            onBlur={onCwdInputBlur}
            onChange={(event) => onCwdInputChange(event.target.value)}
            onFocus={onCwdInputFocus}
            onKeyDown={onCwdInputKeyDown}
            placeholder={placeholder}
            role="combobox"
            spellCheck={false}
            type="text"
            value={cwdQuery}
          />
        </div>
        {suggestionsOpen ? (
          <div
            aria-label="Working directory suggestions"
            className={cn('composer-cwd-suggestions', suggestionsPlacement.above && 'is-above')}
            data-testid="cwd-suggestions"
            id="new-chat-cwd-suggestions"
            ref={suggestionsRef}
            role="listbox"
            style={{ maxHeight: suggestionsPlacement.maxHeight }}
          >
            {cwdSuggestions.map((suggestion, index) => (
              <button
                aria-selected={index === cwdSuggestionIndex}
                className={cn(
                  'composer-cwd-suggestion',
                  index === cwdSuggestionIndex && 'is-active'
                )}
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
        ) : null}
      </div>
      <span className="new-chat-recent-workspace-parent">{note}</span>
    </div>
  );
};

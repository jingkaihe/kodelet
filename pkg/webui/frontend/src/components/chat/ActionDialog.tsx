import React from 'react';
import { cn, showToast } from '../../utils';
import { SettingsDialog } from './SettingsDialog';

/** Runs one change at a time and reports how it went. */
export const useAction = () => {
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState('');
  const run = async (action: () => Promise<unknown>, success?: string): Promise<boolean> => {
    setBusy(true);
    setError('');
    try {
      await action();
      if (success) showToast(success, 'success');
      return true;
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not save the change');
      return false;
    } finally {
      setBusy(false);
    }
  };
  return { busy, error, setError, run };
};

interface ActionDialogProps {
  title: string;
  submitLabel: string;
  success: string;
  initialFocus: string;
  returnFocusSelector?: string;
  danger?: boolean;
  disabled?: boolean;
  /** Shared with the dialog's other buttons, so that only one change runs at a time. */
  action?: ReturnType<typeof useAction>;
  children: React.ReactNode;
  onClose: () => void;
  onSaved?: () => Promise<unknown>;
  onSubmit: () => Promise<unknown>;
}

/** A dialog that saves one change and closes, or stays open and says why it could not. */
export const ActionDialog = ({
  title,
  submitLabel,
  success,
  initialFocus,
  returnFocusSelector = "[data-testid='sidebar-new-project']",
  danger,
  disabled,
  action,
  children,
  onClose,
  onSaved,
  onSubmit,
}: ActionDialogProps) => {
  const own = useAction();
  const { busy, error, run } = action ?? own;

  const submit = async () => {
    if (!(await run(onSubmit, success))) return;
    onClose();
    void onSaved?.();
  };

  return (
    <SettingsDialog
      actions={
        <button
          className={cn('new-chat-primary-button', danger && 'is-danger')}
          disabled={disabled || busy}
          onClick={() => void submit()}
          type="button"
        >
          {submitLabel}
        </button>
      }
      error={error}
      initialFocus={initialFocus}
      onClose={onClose}
      returnFocusSelector={returnFocusSelector}
      testId="project-dialog"
      title={title}
    >
      {children}
    </SettingsDialog>
  );
};

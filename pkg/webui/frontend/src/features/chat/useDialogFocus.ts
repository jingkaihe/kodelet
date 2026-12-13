import { useEffect, useEffectEvent, useRef } from 'react';

const FOCUSABLE_SELECTOR = [
  'button',
  '[href]',
  'input',
  'select',
  'textarea',
  "[contenteditable='true']",
  "[tabindex]:not([tabindex='-1'])",
].join(',');

// Let the browser handle Tab inside the dialog; only wrap at its boundaries.
function wrapTabFocus(event: KeyboardEvent, elements: ArrayLike<HTMLElement>, recover: boolean) {
  const first = elements[0];
  const last = elements[elements.length - 1];
  if (recover || document.activeElement === (event.shiftKey ? first : last)) {
    event.preventDefault();
    (event.shiftKey ? last : first).focus();
  }
}

export function trapTabFocus(
  event: KeyboardEvent,
  container: HTMLElement,
  {
    recoverOutside = false,
    filter,
  }: {
    recoverOutside?: boolean;
    filter?: (element: HTMLElement) => boolean;
  } = {}
) {
  const elements = Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (element) => !element.hasAttribute('disabled') && (!filter || filter(element))
  );
  if (!elements.length) {
    event.preventDefault();
    container.focus();
    return;
  }
  wrapTabFocus(event, elements, recoverOutside && !container.contains(document.activeElement));
}

// Focus management for informational dialogs with buttons and focusable tab panels.
export const useDialogFocus = (
  onClose: (() => void) | undefined,
  returnFocus: string | (() => void)
) => {
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const closeButtonRef = useRef<HTMLButtonElement | null>(null);
  const close = useEffectEvent((event: KeyboardEvent) => {
    if (!onClose || event.isComposing || event.repeat) return;
    event.preventDefault();
    event.stopPropagation();
    onClose();
  });
  const restoreFocus = useEffectEvent((previousFocus: HTMLElement | null) => {
    if (typeof returnFocus === 'function') return returnFocus();
    const target = [previousFocus, ...document.querySelectorAll<HTMLElement>(returnFocus)].find(
      (element) => element?.isConnected && !element.closest('[inert]')
    );
    target?.focus();
  });

  useEffect(() => {
    const previousFocus =
      document.activeElement instanceof HTMLElement && document.activeElement !== document.body
        ? document.activeElement
        : null;
    const focusTimer = window.setTimeout(
      () => (closeButtonRef.current ?? dialogRef.current)?.focus(),
      0
    );
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        close(event);
        return;
      }
      if (event.key !== 'Tab') return;

      const dialog = dialogRef.current;
      const focusable = dialog?.querySelectorAll<HTMLElement>(
        'button:not([disabled]):not([tabindex="-1"]), [tabindex="0"]:not([disabled])'
      );
      if (!dialog || !focusable?.length) return;
      const active = document.activeElement;
      wrapTabFocus(event, focusable, active === dialog || !dialog.contains(active));
    };
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      window.clearTimeout(focusTimer);
      document.removeEventListener('keydown', handleKeyDown, true);
      // A menu trigger may unmount when the dialog opens. Restore focus after inert clears.
      window.setTimeout(() => restoreFocus(previousFocus), 0);
    };
  }, []);

  return { dialogRef, closeButtonRef };
};

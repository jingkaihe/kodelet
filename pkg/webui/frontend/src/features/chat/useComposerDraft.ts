import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react';
import type { PendingImageAttachment } from '../../types';
import { useChatAttachments } from './useChatAttachments';
import type { ChatConversations } from './useChatConversations';
import { useDictation } from './useDictation';

/** Own the editor and attachments per tab, including draft-to-saved handoff. */
export function useComposerDraft({ tabKey, openTabIdsRef, conversationTabs }: ChatConversations) {
  const [draft, setDraft] = useState('');
  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const { attachments, setAttachments, composerProps: attachmentProps } = useChatAttachments();
  // Unsent composer text and images, kept per open tab while another tab is shown.
  const tabComposerRef = useRef(
    new Map<string, { draft: string; attachments: PendingImageAttachment[] }>()
  );
  const composerStateRef = useRef({ draft, attachments });
  composerStateRef.current = { draft, attachments };
  const composerTabKeyRef = useRef(tabKey);
  // Set when a tab turns into its started conversation, which is not a tab switch.
  const replacedTabRef = useRef<{ from: string; to: string } | null>(null);
  const replaceConversationTab = (from: string, to: string) => {
    replacedTabRef.current = { from, to };
    conversationTabs.replace(from, to);
  };
  useLayoutEffect(() => {
    const previousKey = composerTabKeyRef.current;
    if (previousKey === tabKey) return;
    composerTabKeyRef.current = tabKey;
    const replaced = replacedTabRef.current;
    replacedTabRef.current = null;
    if (replaced?.from === previousKey && replaced.to === tabKey) return;
    // Closed and started-in-place tabs leave nothing behind.
    if (openTabIdsRef.current.has(previousKey)) {
      tabComposerRef.current.set(previousKey, composerStateRef.current);
    }
    const restored = tabComposerRef.current.get(tabKey);
    tabComposerRef.current.delete(tabKey);
    setDraft(restored?.draft ?? '');
    setAttachments((current) => restored?.attachments ?? (current.length > 0 ? [] : current));
  }, [tabKey, setAttachments, openTabIdsRef]);
  /**
   * Clears a sent draft from its tab, which may no longer be the one shown. A tab
   * that now holds something else keeps it.
   */
  const clearTabComposer = (
    key: string,
    sent: { draft: string; attachments: PendingImageAttachment[] }
  ) => {
    const holdsSent = (state?: { draft: string; attachments: PendingImageAttachment[] }) =>
      state?.draft === sent.draft &&
      state.attachments.length === sent.attachments.length &&
      state.attachments.every((attachment, index) => attachment.id === sent.attachments[index].id);
    if (composerTabKeyRef.current === key) {
      if (holdsSent(composerStateRef.current)) {
        setDraft('');
        setAttachments([]);
      }
    } else if (holdsSent(tabComposerRef.current.get(key))) {
      tabComposerRef.current.delete(key);
    }
  };

  const forgetDraft = (key: string) => tabComposerRef.current.delete(key);
  return {
    draft,
    setDraft,
    composerRef,
    attachments,
    setAttachments,
    attachmentProps,
    composerTabKeyRef,
    replaceConversationTab,
    clearTabComposer,
    forgetDraft,
  };
}
export type ComposerDraft = ReturnType<typeof useComposerDraft>;

export function useComposerDictation(
  { composerRef, draft, setDraft }: ComposerDraft,
  dictationTargetKey: string,
  higherPriorityDialogOpen: boolean
) {
  const pendingCaret = useRef<number | null>(null);
  const dictationOwner = useRef('');
  const insertDictation = useEffectEvent(
    (text: string, startingDraft: string, caret: number, fromCommand: boolean) => {
      const unchanged = draft === startingDraft;
      const base = fromCommand && unchanged ? '' : draft;
      const position = unchanged ? Math.min(caret, base.length) : base.length;
      const before = base.slice(0, position);
      const after = base.slice(position);
      const insertion = `${before && !/\s$/.test(before) ? ' ' : ''}${text}${after && !/^\s/.test(after) ? ' ' : ''}`;
      pendingCaret.current = before.length + insertion.length;
      setDraft(before + insertion + after);
    }
  );
  const dictation = useDictation({
    targetKey: dictationTargetKey,
    onStart: (fromCommand) => {
      const startingDraft = draft;
      const caret = composerRef.current?.selectionStart ?? draft.length;
      dictationOwner.current = dictationTargetKey;
      pendingCaret.current = null;
      return (text) => insertDictation(text, startingDraft, caret, fromCommand);
    },
  });
  const cancelDictation = dictation.cancel;
  useLayoutEffect(() => {
    if (higherPriorityDialogOpen && dictation.busy) cancelDictation();
  }, [higherPriorityDialogOpen, dictation.busy, cancelDictation]);

  const restoreDictationFocus = useEffectEvent(() => {
    const editor = composerRef.current;
    if (
      !editor ||
      editor.disabled ||
      editor.closest('[inert]') ||
      higherPriorityDialogOpen ||
      dictation.isBusy() ||
      dictationOwner.current !== dictationTargetKey
    )
      return;
    editor.focus();
    if (pendingCaret.current !== null) {
      editor.setSelectionRange(pendingCaret.current, pendingCaret.current);
      pendingCaret.current = null;
    }
  });

  return { dictation, restoreDictationFocus };
}

export function useComposerFocus({ composerRef }: ComposerDraft, blocked: boolean) {
  const [composerFocusRequested, setComposerFocusRequested] = useState(false);
  useEffect(() => {
    if (!composerFocusRequested || blocked) return;
    // Run after overlay focus restoration so closing a panel cannot steal focus back.
    const timer = window.setTimeout(() => {
      if (!composerRef.current?.disabled) composerRef.current?.focus();
      setComposerFocusRequested(false);
    }, 0);
    return () => window.clearTimeout(timer);
  }, [composerFocusRequested, blocked, composerRef]);

  return () => setComposerFocusRequested(true);
}

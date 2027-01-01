import { useCallback, useContext, useEffect, useRef, useState } from 'react';
import { discardTerminalPopOuts } from '../../components/workspace/terminalPopOut';
import { WorkspacePluginsContext } from '../../plugins/workspace';
import apiService from '../../services/api';
import type { AuthPrincipal, Runner, SessionSettings } from '../../types';
import { showToast } from '../../utils';
import { type DraftWorkspace, generateConversationId } from './conversationModel';
import type { ChatConversations } from './useChatConversations';
import { NEW_CHAT_TAB_ID } from './useConversationTabs';

/** Runner availability and draft leases belong to the window, not the selected tab. */
export function useWorkspaceSession({ conversationId, openTabIdsRef }: ChatConversations) {
  const [authPrincipal, setAuthPrincipal] = useState<AuthPrincipal | null>(null);
  const hasWebPlugins = !!useContext(WorkspacePluginsContext);
  const [draftConversationId, setDraftConversationId] = useState(generateConversationId);
  // Tab switches preserve the unsent draft, but a new or abandoned draft gets a new ID.
  const [selection, setSelection] = useState<{ id: string; settings: SessionSettings }>();
  const draftSession = selection?.id === draftConversationId ? selection.settings : undefined;
  const setDraftSession = useCallback(
    (settings: SessionSettings | null) => {
      setSelection(
        settings ? { id: draftConversationId, settings: structuredClone(settings) } : undefined
      );
    },
    [draftConversationId]
  );
  const sessionConversationId = conversationId || draftConversationId;
  const draftWorkspaceRef = useRef<DraftWorkspace | null>(null);
  const draftHeartbeatInFlightRef = useRef(false);
  const [runners, setRunners] = useState<Runner[]>([]);
  const refreshRunners = useCallback(async () => {
    try {
      const response = await apiService.getRunners();
      setRunners(response.runners || []);
    } catch (error) {
      console.error('Failed to load runners', error);
    }
  }, []);

  useEffect(() => {
    void refreshRunners();

    const runnerRefresh = window.setInterval(() => {
      void refreshRunners();
    }, 5000);

    return () => window.clearInterval(runnerRefresh);
  }, [refreshRunners]);

  useEffect(() => {
    let request = 0;
    const refresh = async () => {
      const revision = ++request;
      try {
        const principal = await apiService.getAuthPrincipal();
        if (revision === request) setAuthPrincipal(principal);
      } catch (error) {
        if (revision !== request) return;
        console.error('Failed to load authenticated principal', error);
        setAuthPrincipal(null);
      }
    };
    void refresh();
    // A sign-out or role change in another tab also retires plugin snapshots.
    if (hasWebPlugins) window.addEventListener('focus', refresh);
    const timer = hasWebPlugins ? window.setInterval(refresh, 30_000) : undefined;
    return () => {
      request++;
      window.removeEventListener('focus', refresh);
      window.clearInterval(timer);
    };
  }, [hasWebPlugins]);

  const discardDraftWorkspace = useCallback(() => {
    const workspace = draftWorkspaceRef.current;
    draftWorkspaceRef.current = null;
    if (!workspace || workspace.submitted) return false;
    void (async () => {
      let failed = false;
      // The server's deletion guard is per conversation, not per runner.
      for (const runnerId of workspace.runnerIds) {
        try {
          await apiService.discardDraftWorkspace({
            runnerId,
            conversationId: workspace.conversationId,
          });
          discardTerminalPopOuts(runnerId, workspace.conversationId);
        } catch (error) {
          if ((error as { status?: number })?.status === 409) return;
          console.error('Failed to clean up discarded draft sessions', error);
          failed = true;
        }
      }
      if (failed) showToast('Some discarded draft sessions could not be stopped.', 'error');
    })();
    return true;
  }, []);

  useEffect(() => {
    let disposed = false;
    const heartbeat = async () => {
      const workspace = draftWorkspaceRef.current;
      if (disposed || !workspace || workspace.submitted || draftHeartbeatInFlightRef.current)
        return;
      const stillOwnsDraft = () =>
        !disposed && draftWorkspaceRef.current === workspace && !workspace.submitted;
      draftHeartbeatInFlightRef.current = true;
      try {
        for (const runnerId of workspace.runnerIds) {
          if (!stillOwnsDraft()) return;
          try {
            await apiService.heartbeatDraftWorkspace({
              runnerId,
              conversationId: workspace.conversationId,
            });
          } catch (error) {
            if ((error as { status?: number })?.status === 410 && stillOwnsDraft()) {
              discardDraftWorkspace();
              setDraftConversationId(generateConversationId());
              return;
            }
            // Transport failures are left to the runner's authoritative lease expiry.
          }
        }
      } finally {
        draftHeartbeatInFlightRef.current = false;
      }
    };
    const handlePageShow = () => {
      void heartbeat();
    };
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'visible') void heartbeat();
    };
    const heartbeatTimer = window.setInterval(() => {
      void heartbeat();
    }, 30_000);
    window.addEventListener('pageshow', handlePageShow);
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      disposed = true;
      window.clearInterval(heartbeatTimer);
      window.removeEventListener('pageshow', handlePageShow);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [discardDraftWorkspace]);

  useEffect(() => {
    // A new chat kept in its tab keeps its sessions; once the tab is closed, replaced, or
    // started, they are released.
    const discarded =
      conversationId && !openTabIdsRef.current.has(NEW_CHAT_TAB_ID)
        ? discardDraftWorkspace()
        : false;
    // Submitted and abandoned drafts both need a new identity when returning to new chat.
    setDraftConversationId((draftId) =>
      discarded || draftId === conversationId ? generateConversationId() : draftId
    );
  }, [conversationId, discardDraftWorkspace, openTabIdsRef]);

  return {
    authPrincipal,
    runners,
    draftConversationId,
    draftSession,
    setDraftSession,
    setDraftConversationId,
    sessionConversationId,
    draftWorkspaceRef,
    discardDraftWorkspace,
  };
}
export type WorkspaceSession = ReturnType<typeof useWorkspaceSession>;

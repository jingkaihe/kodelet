import type { ComponentProps } from 'react';
import ChatSidebar, { previewConversation } from '../components/chat/ChatSidebar';
import ConversationTabs from '../components/chat/ConversationTabs';
import { runnerName } from '../utils';
import { useHasWebSlot, WebSlot } from './WebPlugins';

// Project only the public fields; a plugin never needs internal state setters,
// runner connections or an entire conversation to render a navigation row.
export function SidebarSlot(props: ComponentProps<typeof ChatSidebar>) {
  const native = <ChatSidebar {...props} />;
  if (!useHasWebSlot('sidebar')) return native;
  return (
    <WebSlot
      name="sidebar"
      data={{
        activeId: props.activeConversationId,
        loading: props.loading,
        hasMore: Boolean(props.onLoadOlderChats),
        conversations: props.conversations.map((chat) => ({
          id: chat.id,
          sessionMetadata: chat.session?.metadata ?? chat.metadata?.session?.metadata,
          title: previewConversation(chat),
          projectId: chat.projectId,
          runnerId: chat.runnerId,
          cwd: chat.cwd,
          updatedAt: chat.updatedAt,
          running: Boolean(chat.isRunning),
        })),
        projects: props.projects.map(({ id, name, conversationCount }) => ({
          id,
          name,
          conversationCount,
        })),
        runners: props.runners.map((runner) => ({
          id: runner.id,
          name: runnerName(runner),
          connected: runner.connected,
        })),
      }}
      actions={{
        select: props.onSelectConversation,
        newChat(projectId) {
          if (projectId === undefined) return props.onNewChat();
          const project = props.projects.find(({ id }) => id === projectId);
          if (project) props.onNewChatWith({ ...project, projectId });
        },
        newProject: () => props.onProjectDialog({ kind: 'create' }),
        search: props.onSearch,
        hide: () => props.onHide?.(),
        loadOlder(projectId) {
          if (projectId) props.onLoadOlderProjectChats(projectId);
          else props.onLoadOlderChats?.();
        },
        fork: props.onForkConversation,
      }}
    >
      {native}
    </WebSlot>
  );
}

export function TabsSlot(props: ComponentProps<typeof ConversationTabs>) {
  const native = <ConversationTabs {...props} />;
  if (!useHasWebSlot('conversation.tabs')) return native;
  return (
    <WebSlot
      name="conversation.tabs"
      data={{
        activeId: props.activeId,
        tabs: props.tabs.map(({ id, title, cwd, status, draft }) => ({
          id,
          title,
          cwd,
          status: status ?? 'idle',
          draft: Boolean(draft),
        })),
      }}
      actions={{
        select: props.onSelect,
        close: props.onClose,
        reorder: (ids) => props.onReorder?.(ids),
        newChat: props.onNew,
        newChatFrom: (id) => props.onNewChatFrom?.(id),
        configure: (id) => props.onConfigOpen?.(id),
      }}
    >
      {native}
    </WebSlot>
  );
}

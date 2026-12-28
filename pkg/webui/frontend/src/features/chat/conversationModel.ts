import type { ChatRequest, Conversation, PendingImageAttachment, Runner } from '../../types';
import type { ChatContextSettings } from './useChatSettings';

export { generateConversationId } from 'kodelet/web';

export type ChatTarget = Pick<
  ChatRequest,
  'session' | 'projectId' | 'runnerId' | 'environmentProfile' | 'cwd'
>;

/** A new conversation on a remote runner, shown before the server confirms its directory. */
export interface OptimisticRemoteConversation extends ChatTarget {
  conversationId: string;
  runnerId: string;
  confirmed: boolean;
}

/**
 * The project and workspace of a new chat. The server takes omitted settings from the project, so
 * settings the user left at the runner's defaults must be stated.
 */
export const newChatTarget = (
  { projectId, runnerId, environmentProfile, cwd }: ChatContextSettings,
  runner: Runner | undefined
) => ({
  projectId: projectId || undefined,
  runnerId: runnerId || undefined,
  environmentProfile: environmentProfile || (projectId ? 'default' : undefined),
  cwd: cwd.trim() || (projectId ? runner?.workspace.path : undefined),
});

/** Terminal and browser sessions opened for a new chat before its first turn. */
export interface DraftWorkspace {
  conversationId: string;
  runnerIds: Set<string>;
  submitted: boolean;
}

export const normalizeConversation = (conversation: Conversation): Conversation => ({
  ...conversation,
  cwd:
    typeof conversation.cwd === 'string' && conversation.cwd.trim()
      ? conversation.cwd.trim()
      : undefined,
  profile:
    typeof conversation.profile === 'string' && conversation.profile.trim()
      ? conversation.profile.trim()
      : undefined,
  reasoningEffort:
    typeof conversation.reasoningEffort === 'string' && conversation.reasoningEffort.trim()
      ? conversation.reasoningEffort.trim().toLowerCase()
      : undefined,
  environmentProfile:
    typeof conversation.environmentProfile === 'string' && conversation.environmentProfile.trim()
      ? conversation.environmentProfile.trim()
      : undefined,
  messages: (conversation.messages || []).map((message) => ({
    id: message.id,
    anchor: message.anchor,
    extensionId: message.extensionId,
    role: message.role || 'user',
    content: message.content || '',
    kind: message.kind,
    compaction: message.compaction,
    resourceReloadId: message.resourceReloadId,
    toolCalls: message.toolCalls || message.tool_calls || [],
    thinkingText: message.thinkingText,
    thinkingTexts: message.thinkingTexts || [],
  })),
  pendingSteer: (conversation.pendingSteer || []).map((message) => ({
    role: message.role || 'user',
    content: message.content || '',
  })),
  toolResults: conversation.toolResults || {},
});

export const mergeConversationUsage = (
  currentConversation: Conversation | null,
  usage: Conversation['usage']
): Conversation | null => {
  if (!currentConversation || !usage) {
    return currentConversation;
  }

  return {
    ...currentConversation,
    usage,
  };
};

export const buildConversationPreview = (
  prompt: string,
  attachments: PendingImageAttachment[]
): string => {
  const trimmedPrompt = prompt.trim();
  if (trimmedPrompt) {
    return trimmedPrompt;
  }

  if (attachments.length === 1) {
    return attachments[0].name || 'Image attachment';
  }

  if (attachments.length > 1) {
    return `${attachments.length} image attachments`;
  }

  return 'Untitled conversation';
};

export const reconcileStreamCWDForDisplay = (
  canonicalCWD: string | undefined,
  currentCWD: string,
  isRemote: boolean
): string => {
  const canonical = canonicalCWD?.trim();
  const current = currentCWD.trim();
  if (!canonical) {
    return current;
  }

  // Conversation APIs compact paths under the control-plane home directory. Preserve that
  // display form when the live local stream confirms the equivalent absolute path.
  if (
    !isRemote &&
    (current === '~' || current.startsWith('~/')) &&
    (current === '~' || canonical.endsWith(current.slice(1)))
  ) {
    return current;
  }

  return canonical;
};

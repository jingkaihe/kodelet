import type { ChatRenderToolCall, CodeExecutionMetadata } from '../../types';
import { normalizeToolName } from '../tool-renderers/reference';
import { codeCallStatus, toolOutcome } from '../tool-renderers/toolOutcome';

type Outcome = 'failed' | 'blocked' | 'cancelled' | 'unknown';

const plural = (count: number, noun: string) => `${count} ${noun}${count === 1 ? '' : 's'}`;

export const usedToolsLabel = (count: number) => `Used ${plural(count, 'tool')}`;

/**
 * Describe what the finished steps did. Code mode is counted by the calls its
 * scripts made, so the summary reads the same with or without it.
 */
export const summarizeActivity = (tools: ChatRenderToolCall[], thoughts: number) => {
  const outcomes: Record<Outcome, number> = { failed: 0, blocked: 0, cancelled: 0, unknown: 0 };
  let toolCount = 0;
  for (const tool of tools) {
    const calls =
      tool.result?.metadataType === 'code_execute' ||
      normalizeToolName(tool.name) === 'code_execute'
        ? ((tool.result?.metadata as CodeExecutionMetadata | undefined)?.calls ?? [])
        : [];
    toolCount += Math.max(1, calls.length);
    let childUnsuccessful = false;
    for (const call of calls) {
      const status = codeCallStatus(call);
      if (status !== 'done' && status !== 'running') {
        outcomes[status]++;
        childUnsuccessful = true;
      }
    }
    // A script that failed because of its child is one failure, not two.
    const outcome = toolOutcome(tool.result);
    if (outcome) outcomes[outcome.status]++;
    else if (!childUnsuccessful && tool.result?.success === false) outcomes.failed++;
  }
  const label =
    toolCount === 0
      ? `Had ${plural(thoughts, 'thought')}`
      : thoughts === 0
        ? usedToolsLabel(toolCount)
        : `${usedToolsLabel(toolCount)} · had ${plural(thoughts, 'thought')}`;
  return { label, outcomes };
};

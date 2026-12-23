import type { ChatRenderToolCall, CodeExecutionMetadata } from '../../types';
import { getFileChangeSummary } from '../tool-renderers/ApplyPatchRenderer';
import { fileToolChanges } from '../tool-renderers/fileChanges';
import { normalizeToolName } from '../tool-renderers/reference';
import { codeCallDetails, codeCallStatus, toolOutcome } from '../tool-renderers/toolOutcome';

type Outcome = 'failed' | 'blocked' | 'cancelled' | 'unknown';

const plural = (count: number, noun: string) => `${count} ${noun}${count === 1 ? '' : 's'}`;

const editTools = new Set(['apply_patch', 'file_edit', 'file_write']);

/** Counts code mode by the calls its scripts made. */
export const summarizeActivity = (tools: ChatRenderToolCall[], thoughts: number) => {
  const outcomes: Record<Outcome, number> = { failed: 0, blocked: 0, cancelled: 0, unknown: 0 };
  const edits = { added: 0, removed: 0 };
  const addEdits = (tool: ChatRenderToolCall) => {
    for (const change of fileToolChanges(tool)) {
      const { counts } = getFileChangeSummary(change);
      edits.added += counts.added;
      edits.removed += counts.removed;
    }
  };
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
      } else if (editTools.has(call.toolName)) {
        addEdits({
          callId: call.callId,
          name: call.toolName,
          input: JSON.stringify(call.input ?? {}),
          result: codeCallDetails(call).result,
        });
      }
    }
    if (editTools.has(tool.name) && tool.result?.success) addEdits(tool);
    // A script that failed because of its child is one failure, not two.
    const outcome = toolOutcome(tool.result);
    if (outcome) outcomes[outcome.status]++;
    else if (!childUnsuccessful && tool.result?.success === false) outcomes.failed++;
  }
  const used = toolCount > 0 ? `Used ${plural(toolCount, 'tool')}` : '';
  const had = !used
    ? `Had ${plural(thoughts, 'thought')}`
    : thoughts > 0
      ? ` · had ${plural(thoughts, 'thought')}`
      : '';
  return { used, had, outcomes, edits: edits.added + edits.removed > 0 ? edits : undefined };
};

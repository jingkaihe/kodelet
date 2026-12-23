import type { ChatRenderToolCall, CodeExecutionMetadata } from '../../types';
import { getFileChangeSummary } from '../tool-renderers/ApplyPatchRenderer';
import { fileToolChanges } from '../tool-renderers/fileChanges';
import { normalizeToolName } from '../tool-renderers/reference';
import { codeCallDetails, codeCallStatus, toolOutcome } from '../tool-renderers/toolOutcome';

type Outcome = 'failed' | 'blocked' | 'cancelled' | 'unknown';

const plural = (count: number, noun: string) => `${count} ${noun}${count === 1 ? '' : 's'}`;

const editTools = new Set(['apply_patch', 'file_edit', 'file_write']);

/** Collect the files a successful edit changed, and its line counts. */
const addEdits = (
  tool: ChatRenderToolCall,
  edits: { added: number; removed: number },
  files?: Set<string>
) => {
  const changes = fileToolChanges(tool);
  for (const change of changes) {
    const { counts } = getFileChangeSummary(change);
    files?.add(change.path);
    edits.added += counts.added;
    edits.removed += counts.removed;
  }
  if (changes.length === 0) files?.add('');
};

const callTool = (call: CodeExecutionMetadata['calls'][number]): ChatRenderToolCall => ({
  callId: call.callId,
  name: call.toolName,
  input: JSON.stringify(call.input ?? {}),
  result: codeCallDetails(call).result,
});

/**
 * Describe what the finished steps did. Code mode is counted by the calls its
 * scripts made, so the summary reads the same with or without it.
 */
export const summarizeActivity = (tools: ChatRenderToolCall[], thoughts: number) => {
  const outcomes: Record<Outcome, number> = { failed: 0, blocked: 0, cancelled: 0, unknown: 0 };
  const edits = { added: 0, removed: 0 };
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
        addEdits(callTool(call), edits);
      }
    }
    if (editTools.has(tool.name) && tool.result?.success) addEdits(tool, edits);
    // A script that failed because of its child is one failure, not two.
    const outcome = toolOutcome(tool.result);
    if (outcome) outcomes[outcome.status]++;
    else if (!childUnsuccessful && tool.result?.success === false) outcomes.failed++;
  }
  const used = `Used ${plural(toolCount, 'tool')}`;
  const label =
    toolCount === 0
      ? `Had ${plural(thoughts, 'thought')}`
      : thoughts === 0
        ? used
        : `${used} · had ${plural(thoughts, 'thought')}`;
  return { label, outcomes, edits: edits.added + edits.removed > 0 ? edits : undefined };
};

/**
 * Break a finished script's calls down by kind. Failed edits and calls that did
 * not run are left to the outcome counts.
 */
export const callKinds = (calls: CodeExecutionMetadata['calls']) => {
  const files = new Set<string>();
  const edits = { added: 0, removed: 0 };
  let commands = 0;
  let others = 0;
  for (const call of calls) {
    const tool = callTool(call);
    if (toolOutcome(tool.result)) continue;
    if (call.toolName === 'bash') {
      commands++;
    } else if (editTools.has(call.toolName)) {
      if (codeCallStatus(call) !== 'failed') addEdits(tool, edits, files);
    } else {
      others++;
    }
  }
  const kinds: Array<{ text: string; edits?: { added: number; removed: number } }> = [];
  if (files.size > 0) {
    kinds.push({
      text: `edited ${plural(files.size, 'file')}`,
      edits: edits.added + edits.removed > 0 ? edits : undefined,
    });
  }
  if (commands > 0) kinds.push({ text: `ran ${plural(commands, 'command')}` });
  if (others > 0) kinds.push({ text: `used ${plural(others, 'tool')}` });
  return kinds;
};

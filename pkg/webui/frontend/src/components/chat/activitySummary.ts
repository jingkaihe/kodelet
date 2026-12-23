import type { ChatRenderToolCall, CodeExecutionMetadata } from '../../types';
import { getFileChangeSummary } from '../tool-renderers/ApplyPatchRenderer';
import { fileToolChanges } from '../tool-renderers/fileChanges';
import { normalizeToolName } from '../tool-renderers/reference';
import { codeCallDetails, codeCallStatus, toolOutcome } from '../tool-renderers/toolOutcome';

type Outcome = 'failed' | 'blocked' | 'cancelled' | 'unknown';

export interface LineCounts {
  added: number;
  removed: number;
}

const plural = (count: number, noun: string) => `${count} ${noun}${count === 1 ? '' : 's'}`;

const editTools = new Set(['apply_patch', 'file_edit', 'file_write']);

/** Adds up the files and lines that successful edits changed. */
const sumEdits = (tools: ChatRenderToolCall[]) => {
  const files = new Set<string>();
  const lines: LineCounts = { added: 0, removed: 0 };
  for (const tool of tools) {
    const changes = fileToolChanges(tool);
    if (changes.length === 0) files.add('');
    for (const change of changes) {
      const { counts } = getFileChangeSummary(change);
      files.add(change.path);
      lines.added += counts.added;
      lines.removed += counts.removed;
    }
  }
  return { files: files.size, lines: lines.added + lines.removed > 0 ? lines : undefined };
};

const callTool = (call: CodeExecutionMetadata['calls'][number]): ChatRenderToolCall => ({
  callId: call.callId,
  name: call.toolName,
  input: JSON.stringify(call.input ?? {}),
  result: codeCallDetails(call).result,
});

/** Counts code mode by the calls its scripts made. */
export const summarizeActivity = (tools: ChatRenderToolCall[], thoughts: number) => {
  const outcomes: Record<Outcome, number> = { failed: 0, blocked: 0, cancelled: 0, unknown: 0 };
  const edited: ChatRenderToolCall[] = [];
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
        edited.push(callTool(call));
      }
    }
    if (editTools.has(tool.name) && tool.result?.success) edited.push(tool);
    // A script that failed because of its child is one failure, not two.
    const outcome = toolOutcome(tool.result);
    if (outcome) outcomes[outcome.status]++;
    else if (!childUnsuccessful && tool.result?.success === false) outcomes.failed++;
  }
  const used = `Used ${plural(toolCount, 'tool')}`;
  const had = `had ${plural(thoughts, 'thought')}`;
  const label = toolCount === 0 ? `H${had.slice(1)}` : thoughts === 0 ? used : `${used} · ${had}`;
  return { label, outcomes, edits: sumEdits(edited).lines };
};

/** Lists what a script's calls did, leaving failures to the outcome counts. */
export const callKinds = (calls: CodeExecutionMetadata['calls']) => {
  const edited: ChatRenderToolCall[] = [];
  let commands = 0;
  let others = 0;
  for (const call of calls) {
    const tool = callTool(call);
    if (toolOutcome(tool.result)) continue;
    if (call.toolName === 'bash') {
      commands++;
    } else if (editTools.has(call.toolName)) {
      if (codeCallStatus(call) !== 'failed') edited.push(tool);
    } else {
      others++;
    }
  }
  const kinds: Array<{ text: string; edits?: LineCounts }> = [];
  const { files, lines } = sumEdits(edited);
  if (files > 0) kinds.push({ text: `edited ${plural(files, 'file')}`, edits: lines });
  if (commands > 0) kinds.push({ text: `ran ${plural(commands, 'command')}` });
  if (others > 0) kinds.push({ text: `used ${plural(others, 'tool')}` });
  return kinds;
};

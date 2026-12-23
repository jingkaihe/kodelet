import type React from 'react';
import type { ChatRenderToolCall, CodeExecutionMetadata } from '../../types';
import { getFileChangeSummary } from '../tool-renderers/ApplyPatchRenderer';
import { fileToolChanges } from '../tool-renderers/fileChanges';
import { normalizeToolName } from '../tool-renderers/reference';
import { codeCallDetails, codeCallStatus, toolOutcome } from '../tool-renderers/toolOutcome';

type Outcome = 'failed' | 'blocked' | 'cancelled' | 'unknown';

/**
 * Describe what the finished steps did. Code mode is counted by the calls its
 * scripts made, so the summary reads the same with or without it.
 */
export const summarizeActivity = (tools: ChatRenderToolCall[], thoughts = 0) => {
  const files = new Set<string>();
  const edits = { added: 0, removed: 0 };
  const actions = { commands: 0, others: 0, scripts: 0 };
  const outcomes: Record<Outcome, number> = { failed: 0, blocked: 0, cancelled: 0, unknown: 0 };
  let total = 0;

  const addAction = (tool: ChatRenderToolCall, failed: boolean) => {
    // Blocked, cancelled and unknown calls are only counted by outcome.
    if (toolOutcome(tool.result)) return;
    const name = normalizeToolName(tool.name);
    if (name === 'bash') {
      actions.commands++;
    } else if (name === 'apply_patch' || name === 'file_edit' || name === 'file_write') {
      if (failed) return;
      const changes = fileToolChanges(tool);
      for (const change of changes) {
        const { counts } = getFileChangeSummary(change);
        files.add(change.path);
        edits.added += counts.added;
        edits.removed += counts.removed;
      }
      if (changes.length === 0) files.add('');
    } else if (name === 'code_execute') {
      actions.scripts++;
    } else {
      actions.others++;
    }
  };

  for (const tool of tools) {
    const calls =
      tool.result?.metadataType === 'code_execute' ||
      normalizeToolName(tool.name) === 'code_execute'
        ? ((tool.result?.metadata as CodeExecutionMetadata | undefined)?.calls ?? [])
        : [];
    let childUnsuccessful = false;
    for (const call of calls) {
      total++;
      const status = codeCallStatus(call);
      if (status !== 'done' && status !== 'running') {
        outcomes[status]++;
        childUnsuccessful = true;
      }
      addAction(
        {
          callId: call.callId,
          name: call.toolName,
          input: JSON.stringify(call.input ?? {}),
          result: codeCallDetails(call).result,
        },
        status === 'failed'
      );
    }
    const outcome = toolOutcome(tool.result);
    const failed = tool.result?.success === false;
    // A script that failed because of its child is one failure, not two.
    if (outcome || !childUnsuccessful) {
      total++;
      if (outcome) outcomes[outcome.status]++;
      else if (failed) outcomes.failed++;
    }
    if (calls.length === 0) addAction(tool, failed);
  }

  const parts: string[] = [];
  const add = (count: number, verb: string, noun: string) => {
    if (count > 0) parts.push(`${verb}${count} ${noun}${count === 1 ? '' : 's'}`);
  };
  add(files.size, 'edited ', 'file');
  add(actions.commands, 'ran ', 'command');
  add(actions.others, 'used ', 'tool');
  add(actions.scripts, '', 'code execution');
  add(thoughts, '', 'thought');
  if (parts.length === 0) add(total, '', 'tool call');
  const label = parts.join(' · ');
  return {
    label: label.charAt(0).toUpperCase() + label.slice(1),
    edits,
    edited: edits.added + edits.removed > 0,
    outcomes,
    // Whether the label says more about a script than how many tools it called.
    describesCalls: files.size + actions.commands > 0,
  };
};

export const EditCounts: React.FC<{ added: number; removed: number }> = ({ added, removed }) => (
  <>
    <span className="apply-patch-count-added">+{added}</span>{' '}
    <span className="apply-patch-count-removed">-{removed}</span>
  </>
);

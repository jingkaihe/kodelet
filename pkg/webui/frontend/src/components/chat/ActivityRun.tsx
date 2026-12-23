import { Check, ChevronRight } from 'lucide-react';
import React from 'react';
import type { ChatAssistantBlock, ChatRenderToolCall, CodeExecutionMetadata } from '../../types';
import { cn } from '../../utils';
import { getFileChangeSummary } from '../tool-renderers/ApplyPatchRenderer';
import { normalizeToolName } from '../tool-renderers/reference';
import { codeCallDetails, codeCallStatus, toolOutcome } from '../tool-renderers/toolOutcome';
import ChatToolActivity, {
  ActivityRunContext,
  fileToolChanges,
  groupToolCalls,
  toolGroupRowCount,
  toolGroupStaysVisible,
} from './ChatToolActivity';

type ThinkingBlock = Extract<ChatAssistantBlock, { type: 'thinking' }>;
type ToolsBlock = Extract<ChatAssistantBlock, { type: 'tools' }>;
export type ActivityBlock = ThinkingBlock | ToolsBlock;

type Segment =
  | { type: 'thoughts'; key: string; blocks: ThinkingBlock[] }
  | { type: 'live-thought'; key: string; block: ThinkingBlock }
  | { type: 'tools'; key: string; tools: ChatRenderToolCall[] };

/**
 * Join consecutive blocks of one kind. Saved provider messages can split them,
 * so keys come from neighboring calls: positions would change, and close every
 * opened step, when saved history replaces the live transcript.
 */
const activitySegments = (blocks: ActivityBlock[]): Segment[] => {
  const segments: Segment[] = [];
  let lastCall = '';
  blocks.forEach((block, index) => {
    const previous = segments[segments.length - 1];
    if (block.type === 'tools') {
      if (block.tools.length === 0) return;
      if (previous?.type === 'tools') previous.tools = [...previous.tools, ...block.tools];
      else {
        const key = `tools-${block.tools[0].callId || index}`;
        segments.push({ type: 'tools', key, tools: block.tools });
      }
      lastCall = block.tools[block.tools.length - 1].callId || String(index);
    } else if (block.inProgress) {
      segments.push({ type: 'live-thought', key: `live-thought-${index}`, block });
    } else if (previous?.type === 'thoughts') {
      previous.blocks.push(block);
    } else {
      segments.push({ type: 'thoughts', key: `thoughts-${lastCall}`, blocks: [block] });
    }
  });
  return segments;
};

type Outcome = 'failed' | 'blocked' | 'cancelled' | 'unknown';

/**
 * Describe what the finished steps did. Code mode is counted by the calls its
 * scripts made, so the summary reads the same with or without it.
 */
const summarizeActivity = (tools: ChatRenderToolCall[], thoughts: number) => {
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
  return { label: label.charAt(0).toUpperCase() + label.slice(1), edits, outcomes };
};

const outcomeClassNames: Partial<Record<string, string>> = {
  failed: 'code-execution-failure',
  unknown: 'code-execution-warning',
};

export interface ThinkingRenderOptions {
  hidden: boolean;
  isStreaming: boolean;
  onToggle: (open: boolean) => void;
}

interface ActivityRunProps {
  blocks: ActivityBlock[];
  isStreaming: boolean;
  renderThinking: (blocks: ThinkingBlock[], options: ThinkingRenderOptions) => React.ReactNode;
}

/**
 * The thoughts and tool calls between two agent messages. Once more than one
 * step has finished, those steps fold behind a one-line summary. Live progress
 * and inline media stay visible below it.
 */
const ActivityRun: React.FC<ActivityRunProps> = ({ blocks, isStreaming, renderThinking }) => {
  const [expanded, setExpanded] = React.useState(false);
  const segments = activitySegments(blocks);
  const finishedTools: ChatRenderToolCall[] = [];
  let thoughts = 0;
  let steps = 0;
  for (const segment of segments) {
    if (segment.type === 'thoughts') {
      thoughts += segment.blocks.length;
      steps++;
    } else if (segment.type === 'tools') {
      for (const group of groupToolCalls(segment.tools)) {
        if (toolGroupStaysVisible(group)) continue;
        finishedTools.push(...group);
        steps += toolGroupRowCount(group);
      }
    }
  }
  const foldable = steps > 1;
  const folded = foldable && !expanded;
  // Keep a step the user opened on screen when its run would fold.
  const onStepToggle = React.useCallback(
    (open: boolean) => setExpanded((current) => open || (foldable && current)),
    [foldable]
  );
  if (segments.length === 0) return null;
  const summary = foldable ? summarizeActivity(finishedTools, thoughts) : undefined;
  const outcomes = Object.entries(summary?.outcomes ?? {}).filter(([, count]) => count > 0);
  const edited = summary && summary.edits.added + summary.edits.removed > 0;

  return (
    <div className={cn('activity-run', foldable && expanded && 'is-open')}>
      {summary ? (
        <button
          type="button"
          className={cn(
            'tool-summary activity-summary activity-run-summary',
            summary.outcomes.unknown > 0 && 'activity-card-warning'
          )}
          aria-expanded={expanded}
          aria-label={[
            summary.label,
            ...(edited
              ? [`${summary.edits.added} lines added, ${summary.edits.removed} removed`]
              : []),
            ...outcomes.map(([outcome, count]) => `${count} ${outcome}`),
          ].join(', ')}
          onClick={() => setExpanded(!expanded)}
        >
          <span className="activity-marker" aria-hidden="true">
            {summary.outcomes.unknown > 0 ? '!' : <Check size={14} />}
          </span>
          <span className="activity-run-label">
            <span className="tool-summary-text">
              <span>{summary.label}</span>
              <span className="tool-summary-chevron" aria-hidden="true">
                <ChevronRight size={12} />
              </span>
            </span>
            {edited ? (
              <span className="tool-summary-status">
                <span className="apply-patch-count-added">+{summary.edits.added}</span>{' '}
                <span className="apply-patch-count-removed">-{summary.edits.removed}</span>
              </span>
            ) : null}
            {outcomes.map(([outcome, count]) => (
              <span key={outcome} className={cn('tool-summary-status', outcomeClassNames[outcome])}>
                {count} {outcome}
              </span>
            ))}
          </span>
        </button>
      ) : null}
      <ActivityRunContext.Provider value={onStepToggle}>
        <div className="activity-run-steps">
          {segments.map((segment) =>
            segment.type === 'tools' ? (
              <ChatToolActivity key={segment.key} tools={segment.tools} folded={folded} />
            ) : (
              <React.Fragment key={segment.key}>
                {renderThinking(segment.type === 'thoughts' ? segment.blocks : [segment.block], {
                  hidden: folded && segment.type === 'thoughts',
                  isStreaming,
                  onToggle: onStepToggle,
                })}
              </React.Fragment>
            )
          )}
        </div>
      </ActivityRunContext.Provider>
    </div>
  );
};

// Streaming replaces only the changed block, so earlier runs keep their render.
export default React.memo(
  ActivityRun,
  (previous, next) =>
    previous.isStreaming === next.isStreaming &&
    previous.renderThinking === next.renderThinking &&
    previous.blocks.length === next.blocks.length &&
    previous.blocks.every((block, index) => block === next.blocks[index])
);

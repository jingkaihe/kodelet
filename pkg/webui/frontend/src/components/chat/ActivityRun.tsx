import { Check, ChevronRight } from 'lucide-react';
import React from 'react';
import type { ChatAssistantBlock, ChatRenderToolCall } from '../../types';
import { cn } from '../../utils';
import { summarizeActivity } from './activitySummary';
import ChatToolActivity, {
  ActivityRunContext,
  EditCounts,
  groupToolCalls,
  toolGroupStaysVisible,
} from './ChatToolActivity';

type ThinkingBlock = Extract<ChatAssistantBlock, { type: 'thinking' }>;
type ToolsBlock = Extract<ChatAssistantBlock, { type: 'tools' }>;
export type ActivityBlock = ThinkingBlock | ToolsBlock;

type Segment =
  | { type: 'thoughts'; key: string; live: boolean; blocks: ThinkingBlock[] }
  | { type: 'tools'; key: string; tools: ChatRenderToolCall[] };

// Saved messages split blocks differently than streaming, so key segments by call
// rather than position to keep opened steps open when history reloads.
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
      const key = `live-thought-${index}`;
      segments.push({ type: 'thoughts', key, live: true, blocks: [block] });
    } else if (previous?.type === 'thoughts' && !previous.live) {
      previous.blocks.push(block);
    } else {
      const key = `thoughts-${lastCall}`;
      segments.push({ type: 'thoughts', key, live: false, blocks: [block] });
    }
  });
  return segments;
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

/** The thoughts and tool calls between two agent messages, folded behind a summary once finished. */
const ActivityRun: React.FC<ActivityRunProps> = ({ blocks, isStreaming, renderThinking }) => {
  const [expanded, setExpanded] = React.useState(false);
  const segments = activitySegments(blocks);
  const finishedTools: ChatRenderToolCall[] = [];
  let thoughts = 0;
  let thoughtSteps = 0;
  for (const segment of segments) {
    if (segment.type === 'tools') {
      for (const group of groupToolCalls(segment.tools)) {
        if (!toolGroupStaysVisible(group)) finishedTools.push(...group);
      }
    } else if (!segment.live) {
      thoughts += segment.blocks.length;
      thoughtSteps++;
    }
  }
  const foldable = finishedTools.length > 0 || thoughtSteps > 1;
  const folded = foldable && !expanded;
  // Keep a step the user opened on screen when its run would fold.
  const onStepToggle = React.useCallback(
    (open: boolean) => setExpanded((current) => open || (foldable && current)),
    [foldable]
  );
  if (segments.length === 0) return null;
  const summary = foldable ? summarizeActivity(finishedTools, thoughts) : undefined;
  const outcomes = Object.entries(summary?.outcomes ?? {}).filter(([, count]) => count > 0);

  return (
    <div className={cn('activity-run', foldable && expanded && 'is-open')}>
      {summary ? (
        <button
          type="button"
          className={cn(
            'tool-summary activity-summary activity-run-summary',
            !summary.used && 'activity-card-thinking',
            summary.outcomes.unknown > 0 && 'activity-card-warning'
          )}
          aria-expanded={expanded}
          aria-label={[
            summary.used + summary.had,
            ...(summary.edits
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
              <span>
                {summary.used}
                <span className="activity-run-thoughts">{summary.had}</span>
              </span>
              <span className="tool-summary-chevron" aria-hidden="true">
                <ChevronRight size={12} />
              </span>
            </span>
            {summary.edits ? (
              <span className="tool-summary-status">
                <EditCounts {...summary.edits} />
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
                {renderThinking(segment.blocks, {
                  hidden: folded && !segment.live,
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

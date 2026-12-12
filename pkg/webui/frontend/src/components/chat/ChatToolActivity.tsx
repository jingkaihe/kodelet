import { Check, ChevronRight, Minus, X } from 'lucide-react';
import React from 'react';
import type {
  ApplyPatchChange,
  ChatRenderToolCall,
  CodeExecutionMetadata,
  ToolResult,
} from '../../types';
import { cn, formatDuration } from '../../utils';
import Spinner from '../Spinner';
import ToolRenderer from '../ToolRenderer';
import { getFileChangeSummary } from '../tool-renderers/ApplyPatchRenderer';
import BrowserRenderer, { getBrowserMetadata } from '../tool-renderers/BrowserRenderer';
import CodeExecutionRenderer, {
  codeExecutionCallDetails,
  codeExecutionSummary,
} from '../tool-renderers/CodeExecutionRenderer';
import {
  getExtensionToolPresentation,
  normalizeToolName,
  ReferenceCodeBlock,
  ReferenceDiffBlock,
  ReferenceToolKVGrid,
  ReferenceToolNote,
} from '../tool-renderers/reference';
import { formatTaskRunElapsed, getTaskRunSnapshot } from '../tool-renderers/TaskRunRenderer';
import ToolImageAttachments, { imageAttachmentURL } from '../tool-renderers/ToolImageAttachments';
import { codeCallStatus, isClockTool, toolLabel, toolOutcome } from '../tool-renderers/toolOutcome';

interface ChatToolActivityProps {
  tools: ChatRenderToolCall[];
  nested?: boolean;
}

// Ordinary cards reset when their execution phase changes; nested streaming
// rows and their parent keep the user's fold choice through completion, and
// otherwise follow the default (e.g. folding once code execution completes).
export const ActivityDetails: React.FC<
  Omit<React.ComponentProps<'details'>, 'children'> & {
    status: string;
    preserveOpen?: boolean;
    summary: React.ReactNode;
    children: () => React.ReactNode;
  }
> = ({ open, status, preserveOpen = false, summary, children, ...props }) => {
  const phase = status === 'running' || status === 'failed' ? status : 'settled';
  const [userExpanded, setUserExpanded] = React.useState<{ phase: string; open: boolean }>();
  const expanded =
    userExpanded && (preserveOpen || userExpanded.phase === phase) ? userExpanded.open : !!open;
  if (!preserveOpen && userExpanded && userExpanded.phase !== phase) {
    setUserExpanded(undefined);
  }
  const [hasOpened, setHasOpened] = React.useState(expanded);
  // Keep mounted bodies (and their nested fold choices) after the first opening.
  // Capture automatic openings too, even if completion precedes the toggle event.
  if (expanded && !hasOpened) setHasOpened(true);

  return (
    <details
      {...props}
      key={preserveOpen ? 'persistent' : phase}
      open={expanded}
      onToggle={(event) => {
        // Programmatic updates already match expanded; only a mismatch is a user toggle.
        if (event.currentTarget.open !== expanded) {
          setUserExpanded({ phase, open: event.currentTarget.open });
        }
      }}
    >
      {summary}
      {hasOpened || expanded ? children() : null}
    </details>
  );
};

const formatToolInput = (input: string): string => {
  try {
    return JSON.stringify(JSON.parse(input), null, 2);
  } catch {
    return input;
  }
};

const TOOL_INPUT_PREVIEW_LIMIT = 320;

export const formatToolInputPreview = (input: string): string => {
  const formattedInput = formatToolInput(input);
  if (formattedInput.length <= TOOL_INPUT_PREVIEW_LIMIT) {
    return formattedInput;
  }

  return `${formattedInput.slice(0, TOOL_INPUT_PREVIEW_LIMIT).trimEnd()}\n… (${formattedInput.length - TOOL_INPUT_PREVIEW_LIMIT} more characters)`;
};

const parseToolInput = (input: string): Record<string, unknown> | null => {
  try {
    const parsed = JSON.parse(input);
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : null;
  } catch {
    return null;
  }
};

const getMetadataRecord = (toolResult?: ToolResult): Record<string, unknown> | null => {
  const metadata = toolResult?.metadata;
  return metadata && typeof metadata === 'object' ? (metadata as Record<string, unknown>) : null;
};

const getStringField = (
  source: Record<string, unknown> | null,
  ...keys: string[]
): string | undefined => {
  for (const key of keys) {
    const value = source?.[key];
    if (typeof value === 'string' && value.trim().length > 0) {
      return value.trim();
    }
  }

  return undefined;
};

const getStringArrayField = (
  source: Record<string, unknown> | null,
  ...keys: string[]
): string[] => {
  for (const key of keys) {
    const value = source?.[key];
    if (!Array.isArray(value)) {
      continue;
    }

    const items = value
      .filter((item): item is string => typeof item === 'string')
      .map((item) => item.trim())
      .filter(Boolean);

    if (items.length > 0) {
      return items;
    }
  }

  return [];
};

const getNumberField = (
  source: Record<string, unknown> | null,
  ...keys: string[]
): number | undefined => {
  for (const key of keys) {
    const value = source?.[key];
    if (typeof value === 'number' && Number.isFinite(value)) {
      return value;
    }
  }

  return undefined;
};

const collapseWhitespace = (value: string): string => value.replace(/\s+/g, ' ').trim();

const summarizeList = (items: string[]): string | undefined => {
  const values = items.map(collapseWhitespace).filter(Boolean);

  if (values.length === 0) {
    return undefined;
  }

  if (values.length === 1) {
    return values[0];
  }

  return `${values[0]} (+${values.length - 1} more)`;
};

const parseApplyPatchInput = (patchInput: string): ApplyPatchChange[] => {
  const changes: ApplyPatchChange[] = [];

  patchInput.split('\n').forEach((line) => {
    const trimmedLine = line.trim();

    if (trimmedLine.startsWith('*** Add File: ')) {
      changes.push({ operation: 'add', path: trimmedLine.slice('*** Add File: '.length).trim() });
      return;
    }

    if (trimmedLine.startsWith('*** Update File: ')) {
      changes.push({
        operation: 'update',
        path: trimmedLine.slice('*** Update File: '.length).trim(),
      });
      return;
    }

    if (trimmedLine.startsWith('*** Delete File: ')) {
      changes.push({
        operation: 'delete',
        path: trimmedLine.slice('*** Delete File: '.length).trim(),
      });
      return;
    }

    if (trimmedLine.startsWith('*** Move to: ') && changes.length > 0) {
      changes[changes.length - 1].movePath = trimmedLine.slice('*** Move to: '.length).trim();
    }
  });

  return changes;
};

const getApplyPatchChanges = (metadata: Record<string, unknown> | null): ApplyPatchChange[] => {
  const changes = metadata?.changes;
  if (!Array.isArray(changes) || changes.length === 0) {
    return [
      ...getStringArrayField(metadata, 'added').map((path) => ({ operation: 'add', path })),
      ...getStringArrayField(metadata, 'modified').map((path) => ({ operation: 'update', path })),
      ...getStringArrayField(metadata, 'deleted').map((path) => ({ operation: 'delete', path })),
    ];
  }

  return changes.filter((change): change is ApplyPatchChange =>
    Boolean(change && typeof change === 'object' && typeof change.path === 'string')
  );
};

const summarizePatchChanges = (changes: ApplyPatchChange[]): string | undefined =>
  summarizeList(
    changes.map(
      (change) =>
        `${change.operation || 'update'} ${change.path}${change.movePath ? ` → ${change.movePath}` : ''}`
    )
  );

const formatToolSummary = (label: string, value?: string): string => {
  if (!value) {
    return label;
  }

  return `${label}: ${collapseWhitespace(value)}`;
};

const getOpenAIWebSearchSummary = (
  input: Record<string, unknown> | null,
  metadata: Record<string, unknown> | null
): string => {
  const actionType = getStringField(input, 'type', 'action') || getStringField(metadata, 'action');
  const queries = [
    ...getStringArrayField(input, 'queries'),
    ...getStringArrayField(metadata, 'queries'),
  ];
  const query =
    queries[0] ||
    getStringField(input, 'query', 'content') ||
    getStringField(metadata, 'query', 'content');
  const url = getStringField(input, 'url', 'URL') || getStringField(metadata, 'url', 'URL');
  const pattern = getStringField(input, 'pattern') || getStringField(metadata, 'pattern');

  if (actionType === 'open_page') {
    return formatToolSummary('Open page', url || query || pattern || 'URL unavailable');
  }

  if (actionType === 'find_in_page') {
    return formatToolSummary(
      'Find in page',
      pattern && url ? `${pattern} in ${url}` : pattern || url || query || 'target unavailable'
    );
  }

  return formatToolSummary('Web search', query || url || pattern);
};

const getFallbackToolLabel = (toolName: string): string =>
  normalizeToolName(toolName)
    .replace(/_/g, ' ')
    .replace(/\b\w/g, (match) => match.toUpperCase());

const getViewImagePath = (tool: ChatRenderToolCall): string | undefined =>
  getStringField(getMetadataRecord(tool.result), 'path') ||
  getStringField(parseToolInput(tool.input), 'path');

export const getToolSummary = (toolCall: ChatRenderToolCall): string => {
  const outcome = toolOutcome(toolCall.result);
  if (outcome) return `${toolLabel(toolCall.name)} · ${outcome.label}`;
  const normalizedToolName = normalizeToolName(toolCall.name);
  const input = parseToolInput(toolCall.input);
  const metadata = getMetadataRecord(toolCall.result);
  if (normalizedToolName === 'code_execute' || toolCall.result?.metadataType === 'code_execute') {
    return codeExecutionSummary(toolCall.result);
  }
  if (normalizedToolName === 'browser' || toolCall.result?.metadataType === 'browser') {
    const browser = getBrowserMetadata(toolCall.result, toolCall.input);
    switch (browser.action) {
      case 'open':
        return 'Browser: Open';
      case 'navigate':
        return formatToolSummary('Browser', `Go to${browser.url ? ` ${browser.url}` : ''}`);
      case 'screenshot':
        return formatToolSummary('Browser', `Screenshot${browser.path ? ` ${browser.path}` : ''}`);
      case 'evaluate':
        return 'Browser: Run code';
      case 'stop':
        return 'Browser: Stop';
      default:
        return formatToolSummary('Browser', browser.action);
    }
  }
  const presentation = getExtensionToolPresentation(toolCall.result);
  if (presentation) {
    return presentation.summary;
  }
  if (normalizedToolName === 'view_image' || toolCall.result?.metadataType === 'view_image') {
    const image = toolCall.result?.attachments?.find((attachment) => attachment.type === 'image');
    const filename = (getViewImagePath(toolCall) || image?.filename?.trim())?.split('/').pop();
    const status = getToolActivityStatus(toolCall);
    const label =
      status === 'running'
        ? 'Viewing image'
        : status === 'failed'
          ? 'Failed to view image'
          : 'Viewed image';
    return filename ? `${label} ${filename}` : label;
  }
  const images = toolCall.result?.attachments?.filter(
    (attachment) => attachment.type === 'image' && imageAttachmentURL(attachment)
  );
  if (!toolCall.inProgress && images?.length) {
    return `Generated ${images.length === 1 ? 'image' : 'images'}`;
  }
  const taskRun = getTaskRunSnapshot(toolCall.result);
  if (taskRun) {
    return taskRun.title;
  }

  switch (normalizedToolName) {
    case 'clock_now':
      return 'Check time';
    case 'clock_sleep': {
      if (!toolCall.inProgress && toolCall.result) {
        if (!toolCall.result.success) return 'Wait';
        return toolCall.result.outcome === 'interrupted_by_user'
          ? 'Wait interrupted by user message'
          : 'Wait complete';
      }
      const seconds = getNumberField(input, 'seconds');
      return seconds && seconds > 0 && Number.isInteger(seconds)
        ? `Waiting up to ${seconds} ${seconds === 1 ? 'second' : 'seconds'}`
        : 'Waiting';
    }

    case 'bash':
      return formatToolSummary(
        'Bash',
        getStringField(input, 'command') || getStringField(metadata, 'command')
      );

    case 'file_read':
      return formatToolSummary(
        'Read file',
        getStringField(input, 'file_path') || getStringField(metadata, 'filePath')
      );

    case 'file_write':
      return formatToolSummary(
        'Write file',
        getStringField(input, 'file_path') || getStringField(metadata, 'filePath')
      );

    case 'file_edit':
      return formatToolSummary(
        'Edit file',
        getStringField(input, 'file_path') || getStringField(metadata, 'filePath')
      );

    case 'apply_patch':
      return formatToolSummary(
        'Apply patch',
        summarizePatchChanges(getApplyPatchChanges(metadata)) ||
          summarizePatchChanges(parseApplyPatchInput(getStringField(input, 'input') || ''))
      );

    case 'grep_tool': {
      const pattern = getStringField(input, 'pattern') || getStringField(metadata, 'pattern');
      const path = getStringField(input, 'path') || getStringField(metadata, 'path');
      return formatToolSummary(
        'Search',
        pattern && path ? `${pattern} in ${path}` : pattern || path
      );
    }

    case 'glob_tool': {
      const pattern = getStringField(input, 'pattern') || getStringField(metadata, 'pattern');
      const path = getStringField(input, 'path') || getStringField(metadata, 'path');
      return formatToolSummary(
        'Find files',
        pattern && path ? `${pattern} in ${path}` : pattern || path
      );
    }

    case 'web_fetch':
      return formatToolSummary(
        'Fetch URL',
        getStringField(input, 'url') || getStringField(metadata, 'url')
      );

    case 'openai_web_search':
      return getOpenAIWebSearchSummary(input, metadata);

    case 'read_conversation':
      return formatToolSummary(
        'Read conversation',
        getStringField(input, 'conversation_id', 'conversationID', 'conversationId') ||
          getStringField(metadata, 'conversationID', 'conversationId') ||
          getStringField(input, 'goal') ||
          getStringField(metadata, 'goal')
      );

    case 'extension_tool':
      return formatToolSummary(
        'Extension tool',
        getStringField(metadata, 'toolName') || toolCall.name
      );

    case 'reload_resources': {
      const status = getToolActivityStatus(toolCall);
      if (status === 'running') return 'Requesting reload';
      return status === 'failed' ? 'Reload not requested' : 'Reload requested';
    }

    case 'skill': {
      const status = getToolActivityStatus(toolCall);
      if (status === 'running') return 'Loading skill';
      const skillName =
        getStringField(metadata, 'skillName') || getStringField(input, 'skill_name', 'skillName');
      const label = status === 'failed' ? 'Failed to load skill' : 'Loaded skill';
      return skillName ? `${label} ${skillName}` : label;
    }

    default:
      return formatToolSummary(
        getFallbackToolLabel(normalizedToolName),
        getStringField(input, 'path', 'file_path', 'url', 'command', 'pattern') ||
          getStringField(metadata, 'path', 'filePath', 'url', 'command', 'pattern')
      );
  }
};

export const getToolActivityStatus = (toolCall: ChatRenderToolCall): string => {
  const normalizedToolName = normalizeToolName(toolCall.name);
  const metadata = getMetadataRecord(toolCall.result);

  if (toolCall.inProgress || !toolCall.result) {
    return 'running';
  }

  const outcome = toolOutcome(toolCall.result);
  if (outcome) return outcome.status;

  if (!toolCall.result.success) {
    return 'failed';
  }

  if (normalizedToolName === 'code_execute' || toolCall.result.metadataType === 'code_execute') {
    const calls = (toolCall.result.metadata as CodeExecutionMetadata | undefined)?.calls;
    if (calls?.some((call) => codeCallStatus(call) === 'failed')) {
      return 'failed';
    }
  }

  const taskRun = getTaskRunSnapshot(toolCall.result);
  if (taskRun) {
    return formatTaskRunElapsed(taskRun.elapsedMs) || 'done';
  }

  if (normalizedToolName === 'bash') {
    const duration = getNumberField(metadata, 'executionTime');
    const durationText = duration !== undefined ? formatDuration(duration) : '';
    if (durationText) {
      return durationText;
    }
  }

  return 'done';
};

const splitActivitySummary = (summaryText: string): { label: string; detail?: string } => {
  const separatorIndex = summaryText.indexOf(': ');

  if (separatorIndex === -1) {
    return { label: summaryText };
  }

  return {
    label: summaryText.slice(0, separatorIndex),
    detail: summaryText.slice(separatorIndex + 2),
  };
};

const ActivitySummaryText: React.FC<{
  summaryText: string;
}> = ({ summaryText }) => {
  const { label, detail } = splitActivitySummary(summaryText);

  return (
    <span className="tool-summary-text" title={summaryText}>
      {detail ? <span className="sr-only">{summaryText}</span> : null}
      <span
        className={cn('tool-summary-label', detail && 'tool-summary-label-prefix')}
        aria-hidden={detail ? 'true' : undefined}
      >
        {detail ? `${label}:` : label}
      </span>
      {detail ? (
        <span className="tool-summary-detail" aria-hidden="true">
          {' '}
          {detail}
        </span>
      ) : null}
    </span>
  );
};

const FileToolActivity: React.FC<{ tool: ChatRenderToolCall; nested?: boolean }> = ({
  tool,
  nested,
}) => {
  const name = normalizeToolName(tool.name);
  const input = parseToolInput(tool.input);
  const metadata = getMetadataRecord(tool.result);
  const status = getToolActivityStatus(tool);
  const running = status === 'running';
  const failed = status === 'failed';
  let changes: ApplyPatchChange[];
  if (name === 'apply_patch') {
    changes = getApplyPatchChanges(metadata);
    if (changes.length === 0 && (!tool.result?.success || !Array.isArray(metadata?.changes))) {
      changes = parseApplyPatchInput(getStringField(input, 'input') || tool.input);
    }
  } else {
    const path = getStringField(metadata, 'filePath') || getStringField(input, 'file_path');
    changes = path
      ? [
          {
            path,
            operation: name === 'file_read' ? 'read' : name === 'file_write' ? 'write' : 'update',
            unifiedDiff:
              typeof metadata?.unifiedDiff === 'string' ? metadata.unifiedDiff : undefined,
          },
        ]
      : [];
  }

  return (
    <>
      {(changes.length > 0 ? changes : [undefined]).map((change, index) => {
        const file = change ? getFileChangeSummary(change) : undefined;
        const summaryText = file
          ? formatToolSummary(`${file.label} file`, file.path)
          : getToolSummary(tool);
        const showCounts = name !== 'file_read' && change?.unifiedDiff !== undefined;
        return (
          <ActivityDetails
            className={cn(
              'activity-card',
              'activity-file',
              running && 'activity-card-live',
              failed && 'activity-card-error'
            )}
            key={`${change?.path || ''}-${index}`}
            status={status}
            preserveOpen={nested}
            open={!nested && running ? true : undefined}
            summary={
              <summary className="tool-summary activity-summary" title={summaryText}>
                <span className="activity-marker" aria-hidden="true">
                  {running ? <Spinner /> : failed ? <X size={14} /> : <Check size={14} />}
                </span>
                <ActivitySummaryText summaryText={summaryText} />
                {showCounts && file ? (
                  <span className="file-activity-counts">
                    (<span className="apply-patch-count-added">+{file.counts.added}</span>{' '}
                    <span className="apply-patch-count-removed">-{file.counts.removed}</span>)
                  </span>
                ) : null}
                <span className="tool-summary-chevron" aria-hidden="true">
                  <ChevronRight size={12} />
                </span>
                <output
                  className={cn('tool-summary-status', !failed && 'sr-only')}
                  aria-label={`Tool ${status}`}
                >
                  {status}
                </output>
              </summary>
            }
          >
            {() => (
              <div className="activity-detail-content">
                {file && name !== 'file_read' && tool.result ? (
                  <>
                    {failed ? (
                      <div className="apply-patch-error" role="alert">
                        {tool.result.error || 'File operation failed.'}
                      </div>
                    ) : null}
                    {file.lines.length > 0 ? (
                      <ReferenceDiffBlock lines={file.lines} />
                    ) : (
                      <p className="tool-awaiting">No file diff available.</p>
                    )}
                  </>
                ) : tool.result ? (
                  <ToolRenderer
                    isPartial={tool.inProgress}
                    showAttachments={false}
                    toolInput={tool.input}
                    toolResult={tool.result}
                  />
                ) : (
                  <p className="tool-awaiting">Awaiting file result…</p>
                )}
              </div>
            )}
          </ActivityDetails>
        );
      })}
      {tool.result && !tool.inProgress ? <ToolImageAttachments toolResult={tool.result} /> : null}
    </>
  );
};

const ImageToolActivity: React.FC<{ tool: ChatRenderToolCall; nested?: boolean }> = ({
  tool,
  nested,
}) => {
  const status = getToolActivityStatus(tool);
  const running = status === 'running';
  const failed = status === 'failed';
  const summary = getToolSummary(tool);

  return (
    <ActivityDetails
      className={cn(
        'activity-card',
        'activity-image',
        running && 'activity-card-live',
        failed && 'activity-card-error'
      )}
      status={status}
      preserveOpen={nested}
      open={!nested && (running || failed) ? true : undefined}
      summary={
        <summary
          className="tool-summary activity-summary"
          title={getViewImagePath(tool) || summary}
        >
          <span className="activity-marker" aria-hidden="true">
            {running ? <Spinner /> : failed ? <X size={14} /> : <Check size={14} />}
          </span>
          <span className="tool-summary-text">
            <span className="tool-summary-label">{summary}</span>
          </span>
          <span className="tool-summary-chevron" aria-hidden="true">
            <ChevronRight size={12} />
          </span>
          <output className="sr-only" aria-label={`Tool ${status}`}>
            {status}
          </output>
        </summary>
      }
    >
      {() => (
        <div className="activity-detail-content">
          {failed ? (
            <div className="quiet-tool-warning" role="alert">
              {tool.result?.error || 'Image inspection failed.'}
            </div>
          ) : null}
          {tool.result && !running ? <ToolImageAttachments toolResult={tool.result} /> : null}
        </div>
      )}
    </ActivityDetails>
  );
};

const builtinToolNames = new Set([
  'glob_tool',
  'grep_tool',
  'openai_web_search',
  'read_conversation',
  'todo_read',
  'todo_write',
  'web_fetch',
]);

const OutcomeDetails = ({ tool }: { tool: ChatRenderToolCall }) => {
  const { result } = tool;
  const input = tool.input.trim() === '{}' ? '' : tool.input.trim();
  const time =
    !tool.inProgress && isClockTool(tool.name) && result?.success
      ? (typeof result.data === 'string' && result.data) ||
        result.timestamp?.replace(/\.\d+Z$/, 'Z')
      : undefined;
  const error = result?.error || getStringField(getMetadataRecord(result), 'reason');
  if (!input && !time && !error && !tool.detailsNote) {
    return (
      <ReferenceToolNote
        text={tool.inProgress || !result ? 'Awaiting tool result…' : 'No additional details.'}
      />
    );
  }
  return (
    <div className="quiet-tool-detail">
      {input ? (
        <>
          <div className="quiet-tool-line">Input</div>
          <ReferenceCodeBlock content={formatToolInputPreview(input)} language="json" />
        </>
      ) : null}
      {time ? <ReferenceToolKVGrid items={[{ label: 'Time', value: time }]} /> : null}
      <ReferenceToolNote text={error} />
      <ReferenceToolNote text={tool.detailsNote} />
    </div>
  );
};

const toolGroupKind = (tool: ChatRenderToolCall) => {
  const name = normalizeToolName(tool.name);
  if (toolOutcome(tool.result)) return 'outcome';
  if (name === 'code_execute' || tool.result?.metadataType === 'code_execute') return 'code';
  if (name === 'browser' || tool.result?.metadataType === 'browser') return 'browser';
  if (tool.result?.metadataType === 'extension_tool' || getExtensionToolPresentation(tool.result)) {
    return 'extension';
  }
  if (isClockTool(name)) return 'outcome';
  if (name === 'bash') return 'commands';
  if (name === 'view_image' || tool.result?.metadataType === 'view_image') return 'image';
  if (['apply_patch', 'file_edit', 'file_read', 'file_write'].includes(name)) return 'file';
  if (name === 'skill') return 'skill';
  return builtinToolNames.has(name) ? 'tools' : 'extension';
};

const codeExecutionGroupSummary = (tools: ChatRenderToolCall[]) => {
  const metadata = tools.map((tool) => tool.result?.metadata as CodeExecutionMetadata | undefined);
  const calls = metadata.flatMap((meta) => meta?.calls ?? []);
  // Sum parent durations, not child durations: children may execute in parallel.
  // Omit an incomplete total rather than presenting missing timings as zero.
  const duration = metadata.every(
    (meta) => meta && Number.isFinite(meta.durationMs) && meta.durationMs >= 0
  )
    ? formatDuration(
        metadata.reduce((total, meta) => total + (meta?.durationMs ?? 0), 0) * 1_000_000
      )
    : '';
  // A script can fail without a failed child (e.g. a syntax error). Keep those
  // failures visible without counting them as additional failed tool calls.
  const executionFailures = tools.filter(
    (tool, index) =>
      tool.result?.success === false &&
      !toolOutcome(tool.result) &&
      !metadata[index]?.calls?.some((call) => !['done', 'running'].includes(codeCallStatus(call)))
  ).length;
  const { details, unknown } = metadata.some((meta) => Array.isArray(meta?.calls))
    ? codeExecutionCallDetails(calls)
    : { details: [], unknown: false };
  if (executionFailures) {
    details.push({
      text: `${executionFailures} ${executionFailures === 1 ? 'execution' : 'executions'} failed`,
      status: 'failed',
    });
  }
  return { duration, details, unknown };
};

const ChatToolActivity: React.FC<ChatToolActivityProps> = ({ tools, nested = false }) => {
  if (tools.length === 0) {
    return null;
  }

  // Preserve transcript order; only aggregate consecutive calls of the same kind.
  const groups: ChatRenderToolCall[][] = [];
  for (const tool of tools) {
    const previous = groups[groups.length - 1];
    const kind = toolGroupKind(tool);
    if (
      !nested &&
      (kind === 'commands' || kind === 'tools' || kind === 'code') &&
      previous &&
      toolGroupKind(previous[0]) === kind
    ) {
      previous.push(tool);
    } else {
      groups.push([tool]);
    }
  }

  return (
    <div className="activity-stack">
      {groups.map((group, groupIndex) => {
        const toolCall = group[0];
        const kind = toolGroupKind(toolCall);
        if (kind === 'file') {
          return (
            <FileToolActivity
              key={toolCall.callId || `${toolCall.name}-${groupIndex}`}
              tool={toolCall}
              nested={nested}
            />
          );
        }
        if (kind === 'image') {
          return (
            <ImageToolActivity
              key={toolCall.callId || `${toolCall.name}-${groupIndex}`}
              tool={toolCall}
              nested={nested}
            />
          );
        }
        const commands = kind === 'commands';
        const browser = kind === 'browser';
        const codeExecution = kind === 'code';
        const outcome = kind === 'outcome';
        // An interrupted script can still have child snapshots, including warnings.
        const script =
          outcome && normalizeToolName(toolCall.name) === 'code_execute'
            ? (toolCall.result?.metadata as CodeExecutionMetadata | undefined)
            : undefined;
        const codeGroup = codeExecution && group.length > 1;
        const codeSummary =
          codeExecution || script?.calls?.length || script?.items?.length || script?.outputs?.length
            ? codeExecutionGroupSummary(group)
            : undefined;
        // Code media stays inline with selected text, not in an outside gallery.
        // Open these cards initially so previews remain visible on completion.
        const codeMedia =
          codeExecution &&
          group.some((tool) =>
            (tool.result?.metadata as CodeExecutionMetadata | undefined)?.items?.some(
              (item) => item.type === 'image' || item.type === 'artifact'
            )
          );
        const builtin = commands || kind === 'tools';
        const running = group.some((tool) => getToolActivityStatus(tool) === 'running');
        const failedCount = group.filter((tool) => getToolActivityStatus(tool) === 'failed').length;
        // The group check indicates completion; only wholly failed executions get a cross.
        const failed = codeExecution
          ? group.every((tool) => !tool.inProgress && tool.result?.success === false)
          : failedCount > 0;
        const noun = commands ? 'command' : 'tool';
        const description =
          commands && getStringField(parseToolInput(toolCall.input), 'description');
        const summaryText = codeExecution
          ? codeGroup
            ? `${group.length} code executions`
            : 'Code execution'
          : nested
            ? commands && description
              ? `bash · ${collapseWhitespace(description)}`
              : getToolSummary(toolCall)
            : builtin
              ? `${running ? 'Running' : 'Ran'} ${group.length} ${noun}${group.length === 1 ? '' : 's'}`
              : getToolSummary(toolCall);
        const activityStatus = running
          ? 'running'
          : failedCount
            ? 'failed'
            : getToolActivityStatus(toolCall);
        const neutral = activityStatus === 'blocked' || activityStatus === 'cancelled';
        const warning = activityStatus === 'unknown' || codeSummary?.unknown;
        const Marker = failed ? X : neutral ? Minus : Check;

        return (
          <React.Fragment key={toolCall.callId || `${toolCall.name}-${groupIndex}`}>
            <ActivityDetails
              status={activityStatus}
              preserveOpen={nested || !!codeSummary}
              className={cn(
                'activity-card',
                commands && 'activity-command-group',
                kind === 'tools' && 'activity-tool-group',
                codeSummary && 'activity-code-group',
                browser && 'activity-browser',
                outcome && 'activity-outcome',
                neutral && 'activity-card-neutral',
                warning && 'activity-card-warning',
                running && 'activity-card-live',
                failed && 'activity-card-error'
              )}
              open={
                !nested &&
                !outcome &&
                (running || codeMedia || ((browser || kind === 'skill') && failedCount > 0))
                  ? true
                  : undefined
              }
              summary={
                <summary className="tool-summary activity-summary" title={summaryText}>
                  <span className="activity-marker" aria-hidden="true">
                    {warning ? '!' : running ? <Spinner /> : <Marker size={14} />}
                  </span>
                  <ActivitySummaryText summaryText={summaryText} />
                  <span className="tool-summary-chevron" aria-hidden="true">
                    <ChevronRight size={12} />
                  </span>
                  {codeSummary ? (
                    <span className="tool-summary-status">
                      {codeSummary.duration ? (
                        <span
                          className="code-execution-duration"
                          title="Total recorded execution time (excluding model time)"
                        >
                          {codeSummary.duration}
                        </span>
                      ) : null}
                      {codeSummary.details.map((detail, index) => (
                        <React.Fragment key={detail.text}>
                          {codeSummary.duration || index > 0 ? ' · ' : null}
                          <span
                            className={cn(
                              detail.status === 'failed' && 'code-execution-failure',
                              detail.status === 'unknown' && 'code-execution-warning'
                            )}
                          >
                            {detail.text}
                          </span>
                        </React.Fragment>
                      ))}
                    </span>
                  ) : outcome ? null : builtin ? (
                    failedCount > 0 ? (
                      <span className="tool-summary-status">{failedCount} failed</span>
                    ) : null
                  ) : (
                    <output
                      className={
                        kind === 'skill' || (codeExecution && activityStatus === 'done')
                          ? 'sr-only'
                          : 'tool-summary-status'
                      }
                      aria-label={`Tool ${activityStatus}`}
                    >
                      {activityStatus}
                    </output>
                  )}
                </summary>
              }
            >
              {() => (
                <div className="activity-detail-content space-y-2">
                  {group.map((tool, toolIndex) => {
                    const status = getToolActivityStatus(tool);
                    const input = parseToolInput(tool.input);
                    const commandText =
                      getStringField(input, 'command') ||
                      getStringField(getMetadataRecord(tool.result), 'command');
                    return (
                      <section
                        className={commands ? 'command-activity' : 'tool-activity'}
                        key={tool.callId || toolIndex}
                      >
                        {builtin || codeGroup ? (
                          <div className="command-activity-header">
                            {commands ? (
                              <code className="command-activity-command">
                                $ {commandText || 'Receiving command…'}
                              </code>
                            ) : (
                              <ActivitySummaryText summaryText={getToolSummary(tool)} />
                            )}
                            {!(commands && tool.result?.metadata && status === 'failed') ? (
                              <output
                                className={
                                  codeExecution && status === 'done'
                                    ? 'sr-only'
                                    : 'tool-summary-status'
                                }
                                aria-label={`Tool ${status}`}
                              >
                                {status}
                              </output>
                            ) : null}
                          </div>
                        ) : null}
                        {outcome && !codeSummary ? (
                          <OutcomeDetails tool={tool} />
                        ) : normalizeToolName(tool.name) === 'code_execute' && !tool.result ? (
                          <CodeExecutionRenderer
                            isPartial
                            toolInput={tool.input}
                            toolResult={{ toolName: tool.name, success: true }}
                          />
                        ) : browser && !tool.result?.metadata ? (
                          <BrowserRenderer
                            isPartial={tool.inProgress}
                            toolInput={tool.input}
                            toolResult={tool.result}
                          />
                        ) : tool.result ? (
                          <ToolRenderer
                            isPartial={tool.inProgress}
                            showAttachments={browser}
                            toolInput={tool.input}
                            toolResult={tool.result}
                          />
                        ) : (
                          <>
                            <p className="tool-awaiting">
                              {commands ? 'Waiting for command output…' : 'Awaiting tool result…'}
                            </p>
                            {!commands && tool.input ? (
                              <div className="running-tool-input-preview">
                                <ReferenceCodeBlock
                                  content={formatToolInputPreview(
                                    normalizeToolName(tool.name) === 'apply_patch'
                                      ? getStringField(input, 'input') || tool.input
                                      : tool.input
                                  )}
                                  language={
                                    normalizeToolName(tool.name) === 'apply_patch' ? 'diff' : 'json'
                                  }
                                />
                              </div>
                            ) : null}
                          </>
                        )}
                      </section>
                    );
                  })}
                </div>
              )}
            </ActivityDetails>
            {group.map((tool, toolIndex) =>
              !browser && tool.result && !tool.inProgress ? (
                <ToolImageAttachments key={tool.callId || toolIndex} toolResult={tool.result} />
              ) : null
            )}
          </React.Fragment>
        );
      })}
    </div>
  );
};

export default React.memo(ChatToolActivity);

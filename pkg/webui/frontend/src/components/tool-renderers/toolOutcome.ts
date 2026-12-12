import type { CodeExecutionMetadata, ToolResult } from '../../types';

const toolLabels = new Map([
  ['bash', 'Bash'],
  ['file_read', 'Read file'],
  ['file_write', 'Write file'],
  ['file_edit', 'Edit file'],
  ['apply_patch', 'Apply patch'],
  ['code_execute', 'Run code'],
  ['clock_sleep', 'Wait'],
  ['clock_now', 'Check time'],
]);

export const toolLabel = (name: string) => {
  if (!name) return 'Tool';
  const label = toolLabels.get(name.toLowerCase());
  if (label) return label;
  // Keep qualified extension names (including mcp__server__tool) intact.
  return /^[a-z][a-z0-9]*(_[a-z0-9]+)*$/.test(name)
    ? name[0].toUpperCase() + name.slice(1).replace(/_/g, ' ')
    : name;
};

export const isClockTool = (name: string) => name === 'clock_sleep' || name === 'clock_now';

const outcomes = new Map<
  string,
  { status: 'blocked' | 'cancelled' | 'unknown' | 'failed'; label: string }
>([
  ['blocked_by_recipe', { status: 'blocked', label: 'Blocked by recipe' }],
  ['blocked_by_extension', { status: 'blocked', label: 'Blocked by extension' }],
  ['blocked', { status: 'blocked', label: 'Not permitted for this turn' }],
  ['cancelled_before_execution', { status: 'cancelled', label: 'Cancelled before execution' }],
  ['cancelled', { status: 'cancelled', label: 'Cancelled' }],
  ['unknown', { status: 'unknown', label: 'Outcome unknown' }],
  ['invalid_input', { status: 'failed', label: 'Invalid input' }],
]);

const effectiveOutcome = (result?: ToolResult) =>
  result?.outcome || (result?.metadataType === 'blocked' ? 'blocked' : '');

export const toolOutcome = (result?: ToolResult) => outcomes.get(effectiveOutcome(result));

type CodeCall = CodeExecutionMetadata['calls'][number];

// Child details can be absent or just the last live snapshot. In particular,
// an interrupted call with unknown side effects must not look cancelled.
const childOutcome = (call: CodeCall): string => {
  if (call.status === 'unknown') return 'unknown';
  const explicit = call.outcome || effectiveOutcome(call.result);
  if (explicit) return explicit;
  if (call.status === 'blocked' || call.status === 'cancelled') return call.status;
  if (
    call.errorKind === 'cancelled' ||
    call.errorKind === 'blocked' ||
    call.errorKind === 'invalid_input'
  ) {
    return call.errorKind;
  }
  return '';
};

export const codeCallStatus = (call: CodeCall, outcome = childOutcome(call)) => {
  const display = outcomes.get(outcome);
  if (display) return display.status;
  if (call.status === 'running' || call.status === 'queued') return 'running';
  return call.status === 'completed' ? 'done' : 'failed';
};

/** Use the same effective result for parent counts and the nested disclosure. */
export const codeCallDetails = (call: CodeCall): { running: boolean; result?: ToolResult } => {
  const outcome = childOutcome(call);
  const running = codeCallStatus(call, outcome) === 'running';
  if (!call.result && !outcome && (running || !isClockTool(call.toolName))) return { running };
  return {
    running,
    result: {
      ...call.result,
      toolName: call.result?.toolName || call.toolName,
      success: (call.result?.success ?? true) && (running || call.status === 'completed'),
      outcome: outcome || undefined,
    },
  };
};

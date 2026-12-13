import type React from 'react';
import type { BashMetadata, ToolResult } from '../../types';
import { ReferenceTerminal, ReferenceToolNote } from './reference';
import { CopyButton, getStringField, parseToolInput } from './shared';

interface BashRendererProps {
  toolResult: ToolResult;
  toolInput?: string;
  isPartial?: boolean;
}

const BashRenderer: React.FC<BashRendererProps> = ({
  toolResult,
  toolInput,
  isPartial = false,
}) => {
  const meta = toolResult.metadata as BashMetadata;
  if (!meta) return null;

  const description = getStringField(parseToolInput(toolInput), 'description');
  const hasOutput = !!meta.output?.trim();
  const exitCode = meta.exitCode ?? 0;
  const isFailure = !isPartial && (!toolResult.success || exitCode !== 0);
  const hasMeaningfulExitCode = toolResult.success || exitCode !== 0;
  const error = toolResult.error?.trim();
  const showError =
    !isPartial &&
    !toolResult.success &&
    error &&
    (exitCode === 0 || error.replace(/\.$/, '') !== `Command exited with status ${exitCode}`);
  const statusBadgeText = isPartial
    ? 'running'
    : hasMeaningfulExitCode
      ? `exit ${exitCode}`
      : 'failed';
  const emptyOutputText = isPartial
    ? 'Waiting for command output…'
    : 'Command completed without output.';

  return (
    <div className="space-y-2">
      <div className="bash-tool-brief">
        <div className="min-w-0">
          {description ? (
            <div className="bash-tool-description">{description}</div>
          ) : (
            <div className="bash-tool-description is-muted">command output</div>
          )}
        </div>
        <div className="bash-tool-actions">
          <CopyButton className="bash-copy-command" content={meta.command} />
          <span
            className={
              isPartial
                ? 'bash-tool-badge'
                : isFailure
                  ? 'bash-tool-badge is-error'
                  : 'bash-tool-badge is-success'
            }
          >
            {statusBadgeText}
          </span>
        </div>
      </div>

      {showError ? <ReferenceToolNote text={error} /> : null}

      {hasOutput ? (
        <ReferenceTerminal output={meta.output || ''} />
      ) : !isFailure ? (
        <ReferenceToolNote text={emptyOutputText} />
      ) : null}
    </div>
  );
};

export default BashRenderer;

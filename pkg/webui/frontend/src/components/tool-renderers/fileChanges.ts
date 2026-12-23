import type { ApplyPatchChange, ChatRenderToolCall } from '../../types';
import { normalizeToolName } from './reference';
import { getMetadataRecord, getStringField, parseToolInput, stringItems } from './shared';

export const parseApplyPatchInput = (patchInput: string): ApplyPatchChange[] => {
  const changes: ApplyPatchChange[] = [];

  patchInput.split('\n').forEach((line) => {
    const trimmedLine = line.trim();

    const header = /^\*\*\* (Add|Update|Delete) File: /.exec(trimmedLine);
    if (header) {
      changes.push({
        operation: header[1].toLowerCase(),
        path: trimmedLine.slice(header[0].length).trim(),
      });
    } else if (trimmedLine.startsWith('*** Move to: ') && changes.length > 0) {
      changes[changes.length - 1].movePath = trimmedLine.slice('*** Move to: '.length).trim();
    }
  });

  return changes;
};

export const getApplyPatchChanges = (
  metadata: Record<string, unknown> | null
): ApplyPatchChange[] => {
  const changes = metadata?.changes;
  if (!Array.isArray(changes) || changes.length === 0) {
    return [
      ...stringItems(metadata?.added).map((path) => ({ operation: 'add', path })),
      ...stringItems(metadata?.modified).map((path) => ({ operation: 'update', path })),
      ...stringItems(metadata?.deleted).map((path) => ({ operation: 'delete', path })),
    ];
  }

  return changes.filter((change): change is ApplyPatchChange =>
    Boolean(change && typeof change === 'object' && typeof change.path === 'string')
  );
};

export const fileToolChanges = (tool: ChatRenderToolCall): ApplyPatchChange[] => {
  const name = normalizeToolName(tool.name);
  const input = parseToolInput(tool.input);
  const metadata = getMetadataRecord(tool.result);
  if (name === 'apply_patch') {
    const changes = getApplyPatchChanges(metadata);
    return changes.length === 0 && (!tool.result?.success || !Array.isArray(metadata?.changes))
      ? parseApplyPatchInput(getStringField(input, 'input') || tool.input)
      : changes;
  }
  const path = getStringField(metadata, 'filePath') || getStringField(input, 'file_path');
  return path
    ? [
        {
          path,
          operation: name === 'file_read' ? 'read' : name === 'file_write' ? 'write' : 'update',
          unifiedDiff: typeof metadata?.unifiedDiff === 'string' ? metadata.unifiedDiff : undefined,
        },
      ]
    : [];
};

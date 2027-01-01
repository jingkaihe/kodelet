import { homedir } from 'node:os';
import { join } from 'node:path';
import { grade as gradePanel } from './grade.mjs';
export { tasks } from './tasks.mjs';
export { prepare } from './project.mjs';

export const defaultResults = join(homedir(), '.cache/kodelet/panel-evals');
export const subject = 'project panel for wide and narrow screens';
// Count check invocations in code mode, not catalog.describe('panel_check').
export const checkPattern = /(?:\.panel_check|\[['"]panel_check['"]\])\s*\(|\bkodelet panel check\b/;

export const grade = ({ task, trial, folder, ...options }) =>
  gradePanel({
    ...options,
    task,
    delivery: trial.delivery,
    file: task.extension
      ? join(folder, 'workspace', 'kodelet-extension-' + task.id)
      : join(folder, 'published.html'),
  });

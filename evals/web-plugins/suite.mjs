import { homedir } from 'node:os';
import { join } from 'node:path';
import { grade as gradePlugin } from './grade.mjs';
export { tasks } from './tasks.mjs';

export const defaultResults = join(homedir(), '.cache/kodelet/web-plugin-evals');
export const checkPattern = /web-plugin check/;

export const grade = ({ folder, task, ...options }) =>
  gradePlugin({ ...options, task, plugin: join(folder, 'workspace', task.id) });

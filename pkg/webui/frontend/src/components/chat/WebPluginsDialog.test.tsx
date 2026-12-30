import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it, vi } from 'vitest';
import type { InstalledWebPlugin } from '../../types';
import WebPluginsDialog from './WebPluginsDialog';

const api = vi.hoisted(() => ({ getInstalledWebPlugins: vi.fn(), setWebPluginEnabled: vi.fn() }));

vi.mock('../../services/api', () => ({ default: api }));

let server: InstalledWebPlugin[];

beforeEach(() => {
  vi.resetAllMocks();
  server = [
    { name: 'hedgerow', enabled: false },
    {
      name: 'jeeves',
      enabled: true,
      service: { transport: 'stdio' },
      source: { repo: 'jingkaihe/web-plugins', commit: `abcdef1${'0'.repeat(33)}` },
    },
  ];
  api.getInstalledWebPlugins.mockImplementation(async () => server);
  api.setWebPluginEnabled.mockImplementation(async (name: string, enabled: boolean) => {
    server = server.map((plugin) => (plugin.name === name ? { ...plugin, enabled } : plugin));
  });
});

const open = async () => {
  render(<WebPluginsDialog onClose={vi.fn()} />);
  await screen.findByRole('switch', { name: 'jeeves' });
  return userEvent.setup();
};
const toggle = (name: string) => screen.getByRole('switch', { name });
const button = (name: string) => screen.getByRole('button', { name });

it('saves only the switches that changed, then offers to reload', async () => {
  const user = await open();
  expect(toggle('hedgerow')).not.toBeChecked();
  expect(toggle('jeeves')).toBeChecked();
  expect(screen.getByText('Runs a service on the server')).toBeVisible();
  expect(screen.getByText('From jingkaihe/web-plugins at abcdef1')).toBeVisible();

  await user.click(toggle('jeeves'));
  await user.click(toggle('jeeves'));
  expect(button('Save')).toBeDisabled();
  await user.click(toggle('hedgerow'));
  expect(button('Cancel')).toBeVisible();
  expect(api.setWebPluginEnabled).not.toHaveBeenCalled();

  await user.click(button('Save'));
  expect(await screen.findByRole('button', { name: 'Reload now' })).toBeEnabled();
  expect(api.setWebPluginEnabled.mock.calls).toEqual([['hedgerow', true]]);
});

it('shows why a plugin failed on a page', async () => {
  server[0].errors = [{ message: 'Error: boom\n    at x', count: 2, last_seen: '' }];
  await open();
  expect(screen.getByText('Failed: Error: boom')).toBeVisible();
});

it('keeps the changes that failed so that they can be saved again', async () => {
  const user = await open();
  const save = api.setWebPluginEnabled.getMockImplementation();
  api.setWebPluginEnabled.mockImplementation(async (name: string, enabled: boolean) => {
    if (name === 'jeeves') throw new Error('plugin services are off');
    await save?.(name, enabled);
  });
  await user.click(toggle('hedgerow'));
  await user.click(toggle('jeeves'));
  await user.click(button('Save'));
  expect(await screen.findByRole('alert')).toHaveTextContent('plugin services are off');
  expect(toggle('hedgerow')).toBeChecked();
  expect(toggle('jeeves')).not.toBeChecked();

  api.setWebPluginEnabled.mockClear();
  await user.click(button('Save'));
  expect(api.setWebPluginEnabled.mock.calls).toEqual([['jeeves', false]]);
});

it('says how to add the first plugin', async () => {
  server = [];
  render(<WebPluginsDialog onClose={vi.fn()} />);
  expect(await screen.findByText(/None installed/)).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument();
});

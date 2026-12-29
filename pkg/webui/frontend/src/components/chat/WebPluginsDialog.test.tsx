import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { InstalledWebPlugin } from '../../types';
import WebPluginsDialog from './WebPluginsDialog';

const api = vi.hoisted(() => ({ getInstalledWebPlugins: vi.fn(), setWebPluginEnabled: vi.fn() }));
const reload = vi.hoisted(() => vi.fn());

vi.mock('../../services/api', () => ({ default: api }));
vi.mock('../../theme', () => ({ reloadWithPlugins: reload }));

const hedgerow: InstalledWebPlugin = { name: 'hedgerow', digest: 'a', enabled: false };
const jeeves: InstalledWebPlugin = {
  name: 'jeeves',
  digest: 'b',
  enabled: true,
  service: { transport: 'stdio' },
  source: { repo: 'jingkaihe/web-plugins', commit: `abcdef1${'0'.repeat(33)}` },
};

const open = async () => {
  const onClose = vi.fn();
  render(<WebPluginsDialog onClose={onClose} />);
  await screen.findByRole('switch', { name: 'jeeves' });
  return { onClose, user: userEvent.setup() };
};
const toggle = (name: string) => screen.getByRole('switch', { name });
const button = (name: string) => screen.getByRole('button', { name });

describe('WebPluginsDialog', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    api.getInstalledWebPlugins.mockResolvedValue([hedgerow, jeeves]);
    api.setWebPluginEnabled.mockImplementation(async (name: string, enabled: boolean) => ({
      ...(name === 'jeeves' ? jeeves : hedgerow),
      enabled,
    }));
  });

  it('saves only the switches that changed, then offers to reload', async () => {
    const { user } = await open();
    expect(toggle('hedgerow')).not.toBeChecked();
    expect(toggle('jeeves')).toBeChecked();
    expect(screen.getByText('Runs a service on the server')).toBeVisible();
    expect(screen.getByText('From jingkaihe/web-plugins at abcdef1')).toBeVisible();
    expect(screen.getByText('From a folder')).toBeVisible();
    expect(button('Save')).toBeDisabled();

    await user.click(toggle('jeeves'));
    await user.click(toggle('jeeves'));
    expect(button('Save')).toBeDisabled();

    await user.click(toggle('hedgerow'));
    expect(api.setWebPluginEnabled).not.toHaveBeenCalled();
    await user.click(button('Save'));

    await user.click(await screen.findByRole('button', { name: 'Reload now' }));
    expect(api.setWebPluginEnabled.mock.calls).toEqual([['hedgerow', true]]);
    expect(reload).toHaveBeenCalledOnce();
  });

  it('keeps the changes that failed so that they can be saved again', async () => {
    const { user } = await open();
    api.setWebPluginEnabled
      .mockResolvedValueOnce({ ...hedgerow, enabled: true })
      .mockRejectedValueOnce(new Error('plugin services are off'));
    await user.click(toggle('hedgerow'));
    await user.click(toggle('jeeves'));
    await user.click(button('Save'));

    expect(await screen.findByRole('alert')).toHaveTextContent('plugin services are off');
    expect(toggle('hedgerow')).toBeChecked();
    expect(toggle('jeeves')).not.toBeChecked();
    await user.click(button('Save'));
    await screen.findByRole('button', { name: 'Reload now' });
    expect(api.setWebPluginEnabled.mock.calls.slice(2)).toEqual([['jeeves', false]]);
  });

  it('discards unsaved changes on cancel', async () => {
    const { onClose, user } = await open();
    await user.click(toggle('jeeves'));
    await user.click(button('Cancel'));
    expect(onClose).toHaveBeenCalledOnce();
    expect(api.setWebPluginEnabled).not.toHaveBeenCalled();
  });

  it('explains an empty list and a failed load', async () => {
    api.getInstalledWebPlugins.mockResolvedValueOnce([]);
    const { unmount } = render(<WebPluginsDialog onClose={vi.fn()} />);
    expect(await screen.findByText(/None installed/)).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument();
    unmount();

    api.getInstalledWebPlugins.mockRejectedValueOnce(new Error('insufficient permissions'));
    render(<WebPluginsDialog onClose={vi.fn()} />);
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent('insufficient permissions')
    );
  });
});

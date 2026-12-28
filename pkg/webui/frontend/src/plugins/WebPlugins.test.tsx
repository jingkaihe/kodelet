import { fireEvent, render, screen } from '@testing-library/react';
import React, { StrictMode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import apiService from '../services/api';
import { getThemeOptions, setTheme } from '../theme';
import { definePlugin } from './api';
import * as loader from './loader';
import { WebPlugins, WebSlot } from './WebPlugins';

const manifest = { name: 'budget', apiVersion: 1, digest: 'a'.repeat(64) };
const realLoader = loader.loadPlugins;
function setup(activate = definePlugin(() => {})) {
  const list = vi.spyOn(apiService, 'getWebPlugins').mockResolvedValue([manifest]);
  const load = vi.fn(async () => ({ default: activate }));
  vi.spyOn(loader, 'loadPlugins').mockImplementation((plugins) => realLoader(plugins, load));
  const setDraft = vi.fn();
  function Host({ draft }: { draft: string }) {
    return (
      <StrictMode>
        <WebPlugins>
          <WebSlot
            name="composer.footer"
            data={{
              conversationId: 'chat',
              draft,
              attachments: 0,
              context: 'model',
              canStop: false,
              canSubmit: true,
              streaming: false,
              submitLabel: 'Send',
            }}
            actions={{ setDraft, submit: vi.fn(), stop: vi.fn(), focus: vi.fn() }}
          >
            <input aria-label="Native control" />
          </WebSlot>
        </WebPlugins>
      </StrictMode>
    );
  }
  const view = render(<Host draft="first" />);
  return {
    list,
    load,
    setDraft,
    unmount: view.unmount,
    update: (draft: string) => view.rerender(<Host draft={draft} />),
  };
}

afterEach(() => {
  vi.restoreAllMocks();
  document.querySelector('.kodelet-toasts')?.remove();
  window.history.replaceState({}, '', '/');
});

describe('daemon web plugins', () => {
  const forest = {
    name: 'forest',
    label: 'Forest',
    base: 'kodelet',
    css: ':root{--art: trees}',
  } as const;

  it('registers multiple themes alongside slots and only mounts the selected stylesheet in chat', async () => {
    const { unmount } = setup(({ theme, replace }) => {
      theme(forest);
      theme({ ...forest, name: 'sea', label: 'Sea', css: ':root{--art: waves}' });
      replace('composer.footer', () => <span>Plugin footer</span>);
    });
    await screen.findByText('Plugin footer');
    expect(
      getThemeOptions()
        .slice(-2)
        .map(({ id }) => id)
    ).toEqual(['forest', 'sea']);
    const art = () => getComputedStyle(document.documentElement).getPropertyValue('--art');
    expect(art()).toBe('');
    setTheme('forest');
    expect(art()).toBe('trees');
    setTheme('sea');
    expect(art()).toBe('waves');
    setTheme('kodelet');
    expect(art()).toBe('');
    setTheme('forest');
    unmount();
    expect(art()).toBe('');
    setTheme('system');
  });

  it('discards all claims of a plugin that conflicts with an earlier theme', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const { slots, themes, failed } = await realLoader(
      [manifest, { ...manifest, name: 'other' }],
      async (path) => ({
        default: definePlugin(({ theme, replace }) => {
          if (path.includes('/other/')) {
            replace('sidebar', () => null);
            theme({ ...forest, name: 'extra' });
          }
          theme(forest);
        }),
      })
    );
    expect(failed).toEqual(['other']);
    expect(slots).toEqual({});
    expect(themes.map(({ palette }) => palette.id)).toEqual(['forest']);
  });

  it('exposes a pinned service only to a plugin installed with one', async () => {
    const withService = { ...manifest, name: 'notebook', service: true };
    const call = vi.fn().mockResolvedValue([]);
    const bind = vi.spyOn(apiService, 'pluginService').mockReturnValue({ call });
    const activated: string[] = [];
    const result = await realLoader([manifest, withService], async (path) => ({
      default: definePlugin(async ({ service }) => {
        if (!service) return;
        activated.push(path);
        await service.call('notes.list');
      }),
    }));
    expect(result.failed).toEqual([]);
    expect(activated).toEqual([`/api/web-plugins/notebook/${manifest.digest}.js`]);
    expect(bind).toHaveBeenCalledExactlyOnceWith(withService);
    expect(call).toHaveBeenCalledExactlyOnceWith('notes.list');
  });

  it('loads once, shares React, and lets a wrapper keep native state while reading live props and acting', async () => {
    const activate = vi.fn(
      definePlugin(({ apiVersion, React: shared, replace }) => {
        expect(shared).toBe(React);
        expect(apiVersion).toBe(1);
        replace('composer.footer', function Footer({ BuiltIn, data, actions }) {
          const [count, setCount] = shared.useState(0);
          return (
            <>
              <BuiltIn />
              <button
                type="button"
                onClick={() => {
                  setCount(count + 1);
                  actions.setDraft('edited');
                }}
              >
                {data.draft} {count}
              </button>
            </>
          );
        });
      })
    );
    const { load, update, setDraft } = setup(activate);
    fireEvent.click(await screen.findByRole('button', { name: 'first 0' }));
    expect(load).toHaveBeenCalledWith(`/api/web-plugins/budget/${manifest.digest}.js`);
    expect(activate).toHaveBeenCalledTimes(1);
    expect(setDraft).toHaveBeenCalledWith('edited');
    const input = screen.getByLabelText('Native control');
    input.focus();
    update('second');
    expect(screen.getByLabelText('Native control')).toBe(input);
    expect(input).toHaveFocus();
    expect(screen.getByRole('button', { name: 'second 1' })).toBeVisible();
  });

  it('does not import incompatible or malformed modules, rolls back failed activation and rejects conflicting claims', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const load = vi.fn(async (path: string) => ({
      default: definePlugin(({ replace }) => {
        replace('composer.footer', () => null);
        if (path.includes('broken')) throw new Error('stop');
      }),
    }));
    const { slots, failed } = await realLoader(
      [
        { ...manifest, name: 'unsupported', apiVersion: 2 },
        { ...manifest, name: '../other' },
        { ...manifest, digest: 'bad' },
        { ...manifest, name: 'broken' },
        manifest,
        { ...manifest, name: 'other' },
      ],
      load
    );
    expect(load).toHaveBeenCalledTimes(3);
    expect(slots['composer.footer']?.plugin).toBe('budget');
    expect(failed).toEqual(['unsupported', '../other', 'budget', 'broken', 'other']);
  });

  it('restores the native control for a render error and reports the failure', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    setup(({ replace }) =>
      replace('composer.footer', () => {
        throw new Error('crash');
      })
    );
    expect(await screen.findByRole('alert')).toHaveTextContent('“budget” failed');
    expect(screen.getByLabelText('Native control')).toBeVisible();
  });

  it('never loads page code in safe mode, even after in-app navigation', () => {
    window.history.replaceState({}, '', '/?safe-mode=1');
    const { list, load, update } = setup();
    expect(screen.getByText(/Safe mode/)).toBeVisible();
    window.history.replaceState({}, '', '/c/next');
    update('next');
    fireEvent.focus(window);
    expect(list).not.toHaveBeenCalled();
    expect(load).not.toHaveBeenCalled();
    expect(screen.getByLabelText('Native control')).toBeVisible();
  });

  it('detects a replaced bundle without importing it or removing the original before reload', async () => {
    const { list, load } = setup(({ replace }) =>
      replace('composer.footer', () => <span>version one</span>)
    );
    expect(await screen.findByText('version one')).toBeVisible();
    expect(screen.queryByLabelText('Native control')).toBeNull();
    list.mockResolvedValue([{ ...manifest, digest: 'b'.repeat(64) }]);
    fireEvent.focus(window);
    expect(await screen.findByRole('button', { name: 'Reload' })).toBeVisible();
    expect(screen.getByText('version one')).toBeVisible();
    expect(load).toHaveBeenCalledTimes(1);
  });
});

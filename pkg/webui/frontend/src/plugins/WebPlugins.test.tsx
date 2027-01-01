import { fireEvent, render, renderHook, screen } from '@testing-library/react';
import React, { StrictMode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import apiService from '../services/api';
import { getThemeOptions, setTheme } from '../theme';
import { definePlugin } from './api';
import * as loader from './loader';
import { WebPlugins, WebSlot } from './WebPlugins';
import {
  usePluginWorkspace,
  useWebWorkspace,
  WorkspaceContext,
  WorkspacePluginsContext,
  workspacePlugins,
} from './workspace';

const manifest = { name: 'budget', apiVersion: 1, digest: 'a'.repeat(64) };
const realLoader = loader.loadPlugins;
function setup(activate = definePlugin(() => {}), plugins = { [manifest.name]: activate }) {
  const manifests = Object.keys(plugins).map((name) => ({ ...manifest, name }));
  const list = vi.spyOn(apiService, 'getWebPlugins').mockResolvedValue(manifests);
  const load = vi.fn(async (path: string) => ({ default: plugins[path.split('/')[3]] }));
  vi.spyOn(loader, 'loadPlugins').mockImplementation((plugins) => realLoader(plugins, load));
  const setDraft = vi.fn();
  function Host({ draft }: { draft: string }) {
    return (
      <StrictMode>
        <WebPlugins>
          <WebSlot
            name="message.footer"
            data={{ conversationId: 'chat', role: 'assistant', text: 'Hello', streaming: false }}
            actions={{ copy: vi.fn() }}
          >
            <span>Native footer</span>
          </WebSlot>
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
    const { slots, themes, statuses } = await realLoader(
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
    expect(statuses).toMatchObject([
      { name: 'budget', themes: ['forest'] },
      { name: 'other', slots: [], error: expect.stringContaining('already registered: forest') },
    ]);
    expect(statuses[0].error).toBeUndefined();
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
    expect(result.statuses.some(({ error }) => error)).toBe(false);
    expect(activated).toEqual([`/api/web-plugins/notebook/${manifest.digest}.js`]);
    expect(bind).toHaveBeenCalledExactlyOnceWith(withService);
    expect(call).toHaveBeenCalledExactlyOnceWith('notes.list');
  });

  it('binds service calls to the current workspace only with both approvals and live RPC', async () => {
    const both = { ...manifest, runnerRpc: true, service: true };
    const serviceOnly = { ...manifest, name: 'notes', service: true };
    const runnerOnly = { ...manifest, name: 'files', runnerRpc: true };
    const registry = workspacePlugins('v1', [both, serviceOnly, runnerOnly], []);
    const runner = { runnerId: 'peer', generation: 4 };
    const settings = { cwd: '/work', profile: 'model', environmentProfile: 'env' };
    let selection: Parameters<typeof useWebWorkspace>[1] = {
      ...runner,
      ...settings,
      kind: 'draft',
      id: 'draft-1',
      available: true,
      rpc: true,
    };
    function Chat({ children }: React.PropsWithChildren) {
      const scope = useWebWorkspace({ id: 'person', roles: ['terminal'] }, selection);
      return <WorkspaceContext.Provider value={scope}>{children}</WorkspaceContext.Provider>;
    }
    const { result, rerender } = renderHook(
      () => ({
        both: usePluginWorkspace(both),
        serviceOnly: usePluginWorkspace(serviceOnly),
        runnerOnly: usePluginWorkspace(runnerOnly),
      }),
      {
        wrapper: ({ children }) => (
          <WorkspacePluginsContext.Provider value={registry}>
            <Chat>{children}</Chat>
          </WorkspacePluginsContext.Provider>
        ),
      }
    );
    expect(result.current.serviceOnly?.runnerId).toBe(runner.runnerId);
    expect(result.current.serviceOnly?.service).toBeUndefined();
    expect(result.current.runnerOnly?.service).toBeUndefined();
    expect(result.current.runnerOnly?.runner).toBeDefined();

    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation(async () => Response.json({ result: 1 }));
    const draft = result.current.both?.service;
    await expect(draft?.call('review')).resolves.toBe(1);
    expect(JSON.parse(String(fetch.mock.calls[0][1]?.body)).target).toEqual({
      ...runner,
      ...settings,
      kind: 'draft',
      draftId: 'draft-1',
    });

    selection = { ...selection, kind: 'saved', id: 'chat' };
    rerender();
    await expect(draft?.call('review')).rejects.toMatchObject({ code: 'stale_target' });
    const saved = result.current.both?.service;
    const pending = saved?.call('review');
    expect(JSON.parse(String(fetch.mock.calls[1][1]?.body)).target).toEqual({
      ...runner,
      kind: 'saved',
      conversationId: 'chat',
    });

    selection = { ...selection, rpc: false };
    rerender();
    expect(result.current.both?.conversationId).toBe('chat');
    expect(result.current.both?.service).toBeUndefined();
    expect(fetch.mock.calls[1][1]?.signal?.aborted).toBe(true);
    await expect(pending).rejects.toMatchObject({ code: 'stale_target' });
    await expect(saved?.call('review')).rejects.toMatchObject({ code: 'stale_target' });
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('registers panels in order, and rolls back the whole plugin on invalid or duplicate panels', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const panel = { id: 'files', title: 'Files', icon: 'folder', component: () => null } as const;
    let late: () => void = () => {};
    const invalid = [
      panel,
      { ...panel, id: 'Bad' },
      { ...panel, id: 'empty', title: ' ' },
      { ...panel, id: 'icon', icon: 'constructor' },
      { ...panel, id: 'no-binding', requiresRunner: true },
      { ...panel, id: 'component', component: 'div' },
    ];
    const plugins = [
      { ...manifest, name: 'a' },
      ...invalid.map((_, i) => ({ ...manifest, name: `bad-${i}` })),
      { ...manifest, name: 'z' },
    ];
    const result = await realLoader(plugins, async (path) => ({
      default: definePlugin(({ registerWorkspacePanel: register, replace }) => {
        if (!register) throw new Error('Missing registration');
        replace('sidebar', () => null);
        register(panel);
        if (path.includes('/bad-')) {
          register(invalid[Number(path.split('/')[3].slice(4))] as typeof panel);
        } else if (path.includes('/a/')) {
          register({ ...panel, id: 'second' });
          late = () => register({ ...panel, id: 'late' });
        }
      }),
    }));
    expect(result.panels.map(({ view }) => view)).toEqual([
      'plugin:a:files',
      'plugin:a:second',
      'plugin:z:files',
    ]);
    expect(result.slots.sidebar?.map(({ plugin }) => plugin.name)).toEqual(['a', 'z']);
    expect(result.statuses[0].panels).toEqual(['files', 'second']);
    expect(result.statuses.filter(({ error }) => error)).toHaveLength(invalid.length);
    expect(() => late()).toThrow('activation');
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

  it('does not import incompatible or malformed modules, and rolls back failed activation', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const load = vi.fn(async (path: string) => ({
      default: definePlugin(({ replace }) => {
        replace('composer.footer', () => null);
        if (path.includes('broken')) throw new Error('stop');
        if (path.includes('twice')) replace('composer.footer', () => null);
      }),
    }));
    const { slots, statuses } = await realLoader(
      [
        { ...manifest, name: 'unsupported', apiVersion: 2 },
        { ...manifest, name: '../other' },
        { ...manifest, digest: 'bad' },
        { ...manifest, name: 'broken' },
        { ...manifest, name: 'twice' },
        manifest,
        { ...manifest, name: 'other' },
      ],
      load
    );
    expect(load).toHaveBeenCalledTimes(4);
    expect(slots['composer.footer']?.map(({ plugin }) => plugin.name)).toEqual(['budget', 'other']);
    const failed = statuses.filter(({ error }) => error).map(({ name }) => name);
    expect(failed).toEqual(['unsupported', '../other', 'budget', 'broken', 'twice']);
  });

  it('restores native controls and reports each slot failure while retaining the first on the page', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const report = vi.spyOn(apiService, 'reportWebPluginError').mockResolvedValue();
    const { update } = setup(({ replace }) => {
      replace('message.footer', () => {
        throw new Error('message crash');
      });
      replace('composer.footer', ({ data, BuiltIn }) => {
        if (data.draft === 'second') throw new Error('composer crash');
        return <BuiltIn />;
      });
    });
    expect(await screen.findByRole('alert')).toHaveTextContent('“budget” failed');
    expect(screen.getByText('Native footer')).toBeVisible();
    const first = expect.stringContaining('message crash');
    expect(report).toHaveBeenCalledWith('budget', manifest.digest, first);

    update('second');
    expect(screen.getByLabelText('Native control')).toBeVisible();
    expect(report).toHaveBeenCalledWith(
      'budget',
      manifest.digest,
      expect.stringContaining('composer crash')
    );
    expect(window.kodeletWebPlugins).toMatchObject([{ name: 'budget', error: first }]);
  });

  it('loads the css export of plugins that activate, and removes it with the page', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    vi.spyOn(apiService, 'reportWebPluginError').mockResolvedValue();
    const { load, unmount } = setup(undefined, {
      a: definePlugin(({ replace }) => replace('composer.footer', () => <span>Loaded</span>)),
      b: definePlugin(() => {
        throw new Error('stop');
      }),
      c: definePlugin(() => {}),
    });
    const activate = load.getMockImplementation();
    load.mockImplementation(async (path) => ({
      default: definePlugin(() => {}),
      ...(await activate?.(path)),
      css: path.includes('/c/')
        ? (42 as unknown as string)
        : `:root{--${path.split('/')[3]}: "<b>"}`,
    }));
    await screen.findByText('Loaded');
    const value = (name: string) =>
      getComputedStyle(document.documentElement).getPropertyValue(name);
    expect(value('--a')).toBe('"<b>"');
    expect(value('--b')).toBe('');
    expect(window.kodeletWebPlugins?.map(({ error }) => Boolean(error))).toEqual([
      false,
      true,
      true,
    ]);
    unmount();
    expect(value('--a')).toBe('');
  });

  it('lets plugins share a slot, and keeps the others when one crashes', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    vi.spyOn(apiService, 'reportWebPluginError').mockResolvedValue();
    const label = (text: string) =>
      definePlugin(({ replace }) =>
        replace('composer.footer', ({ BuiltIn }) => (
          <>
            <BuiltIn />
            <span>{text}</span>
          </>
        ))
      );
    const crash = definePlugin(({ replace }) =>
      replace('composer.footer', () => {
        throw new Error('crash');
      })
    );
    const { update } = setup(undefined, { a: label('First'), b: crash, c: label('Third') });
    expect(await screen.findByText('First')).toBeVisible();
    expect(screen.getByText('Third')).toBeVisible();
    const input = screen.getByLabelText('Native control');
    update('second');
    expect(screen.getByLabelText('Native control')).toBe(input);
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

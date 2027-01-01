import { renderHook } from '@testing-library/react';
import type { PropsWithChildren } from 'react';
import { expect, it } from 'vitest';
import type { AuthPrincipal } from '../types';
import {
  registerPanel,
  useWebWorkspace,
  type WorkspacePlugins,
  WorkspacePluginsContext,
} from './workspace';

const principal = { id: 'person', roles: ['terminal'] };
const plugins: WorkspacePlugins = {
  panels: [],
  versions: new Map([['example', 'v1']]),
  revision: 'v1',
};
registerPanel({ name: 'example', apiVersion: 1, digest: 'v1' }, plugins.panels, {
  id: 'local',
  title: 'Local',
  icon: 'note',
  component: () => null,
});

function useSelection(user: AuthPrincipal | null) {
  return useWebWorkspace({
    runner: {
      id: 'runner',
      host: { instanceId: 'host', hostname: 'worker', os: 'linux', arch: 'arm64' },
      workspace: { path: '/work', name: 'work' },
      manifestChanged: false,
      status: 'idle',
      connected: true,
      generation: 1,
      workspaceRpc: true,
    },
    id: 'saved',
    kind: 'saved',
    cwd: '/work',
    profile: '',
    environmentProfile: '',
    principal: user,
  });
}

it.each([
  null,
  { id: 'anonymous', roles: ['admin'] },
])('withholds workspace metadata and UI-only panels without a signed-in principal (%j)', (signedOut) => {
  const { result, rerender } = renderHook(useSelection, {
    initialProps: signedOut as AuthPrincipal | null,
    wrapper: ({ children }: PropsWithChildren) => (
      <WorkspacePluginsContext.Provider value={plugins}>
        {children}
      </WorkspacePluginsContext.Provider>
    ),
  });
  expect(result.current.scope).toBeNull();
  expect(result.current.pluginPanels).toEqual([]);

  rerender(principal);
  const live = result.current.scope;
  expect(live?.target).toMatchObject({ conversationId: 'saved' });
  expect(result.current.pluginPanels).toHaveLength(1);

  rerender(signedOut);
  expect(live?.signal.aborted).toBe(true);
  expect(result.current.scope).toBeNull();
  expect(result.current.pluginPanels).toEqual([]);

  rerender(principal);
  expect(result.current.scope?.signal.aborted).toBe(false);
  expect(result.current.scope?.key).not.toBe(live?.key);
});

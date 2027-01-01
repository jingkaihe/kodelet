import React from 'react';
import apiService from '../../services/api';
import type { InstalledWebPlugin } from '../../types';
import { useAction } from './ActionDialog';
import { SettingsDialog } from './SettingsDialog';

const describe = ({ service, runnerRpc }: InstalledWebPlugin): string => {
  if (!service && !runnerRpc) return 'Runs in the browser only';
  return [
    service &&
      (service.transport === 'http' ? 'Uses an external service' : 'Runs a service on the server'),
    runnerRpc &&
      `Calls ${runnerRpc.extension} v${runnerRpc.version} on runners: ${runnerRpc.methods.join(', ')}`,
  ]
    .filter(Boolean)
    .join(' · ');
};

/** Lets an administrator turn the server's web plugins on and off for everyone. */
const WebPluginsDialog = ({ onClose }: { onClose: () => void }) => {
  const [plugins, setPlugins] = React.useState<InstalledWebPlugin[]>();
  const [wanted, setWanted] = React.useState<Record<string, boolean>>({});
  const [saved, setSaved] = React.useState(false);
  const { busy, error, run } = useAction();
  const load = async () => setPlugins(await apiService.getInstalledWebPlugins());
  const open = React.useEffectEvent(() => run(load));

  React.useEffect(() => {
    void open();
  }, []);

  const isOn = ({ name, enabled }: InstalledWebPlugin) => wanted[name] ?? enabled;
  const changed = plugins?.filter((plugin) => isOn(plugin) !== plugin.enabled) ?? [];
  const reload = saved && changed.length === 0;

  const save = () =>
    run(async () => {
      try {
        for (const plugin of changed) {
          await apiService.setWebPluginEnabled(plugin.name, isOn(plugin));
        }
      } finally {
        await load();
      }
      setSaved(true);
    });

  return (
    <SettingsDialog
      actions={
        plugins?.length ? (
          <button
            className="new-chat-primary-button"
            disabled={busy || !(changed.length || saved)}
            // Drops the query string too, which leaves safe mode.
            onClick={() =>
              reload ? window.location.assign(window.location.pathname) : void save()
            }
            type="button"
          >
            {reload ? 'Reload now' : 'Save'}
          </button>
        ) : null
      }
      closeLabel="Close web plugins"
      dismissLabel={changed.length ? 'Cancel' : 'Close'}
      error={error}
      initialFocus=".new-chat-secondary-button"
      onClose={onClose}
      returnFocusSelector=".sidebar-account-trigger, [data-testid='sidebar-web-plugins']"
      testId="web-plugins-dialog"
      title="Web plugins"
    >
      <div className="grid gap-4 font-mono text-[0.8rem]">
        <span className="new-chat-recent-workspace-parent">
          Changes apply to everyone on this server.
        </span>
        {plugins?.map((plugin) => (
          <label
            className="flex cursor-pointer items-center justify-between gap-3"
            key={plugin.name}
          >
            <span className="grid min-w-0">
              <span className="font-semibold">{plugin.name}</span>
              <span className="new-chat-recent-workspace-parent">{describe(plugin)}</span>
              <span className="new-chat-recent-workspace-parent">
                {plugin.source
                  ? `From ${plugin.source.repo} at ${plugin.source.commit.slice(0, 7)}`
                  : 'From a folder'}
              </span>
              {plugin.errors?.length ? (
                <span className="truncate text-kodelet-error" title={plugin.errors.at(-1)?.message}>
                  Failed: {plugin.errors.at(-1)?.message.split('\n')[0]}
                </span>
              ) : null}
            </span>
            <input
              aria-label={plugin.name}
              checked={isOn(plugin)}
              className="settings-switch"
              disabled={busy}
              onChange={(event) => setWanted({ ...wanted, [plugin.name]: event.target.checked })}
              // biome-ignore lint/a11y/useAriaPropsForRole: a checkbox reports its own checked state
              role="switch"
              type="checkbox"
            />
          </label>
        ))}
        {plugins?.length === 0 ? (
          <span>
            None installed. Add them with <code>kodelet plugin add owner/repo</code>.
          </span>
        ) : null}
        <output className="new-chat-recent-workspace-parent">
          {reload
            ? 'Saved. Reload to update this page. Other open pages will be asked to reload.'
            : null}
        </output>
      </div>
    </SettingsDialog>
  );
};

export default WebPluginsDialog;

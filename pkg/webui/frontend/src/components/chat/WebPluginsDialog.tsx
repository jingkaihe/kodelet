import React from 'react';
import apiService from '../../services/api';
import { reloadWithPlugins } from '../../theme';
import type { InstalledWebPlugin } from '../../types';
import { useAction } from './ActionDialog';
import { SettingsDialog } from './SettingsDialog';

const describe = ({ service }: InstalledWebPlugin): string => {
  if (!service) return 'Runs in the browser only';
  return service.transport === 'http' ? 'Uses an external service' : 'Runs a service on the server';
};

/** Lets an administrator turn the server's web plugins on and off for everyone. */
const WebPluginsDialog = ({ onClose }: { onClose: () => void }) => {
  const [plugins, setPlugins] = React.useState<InstalledWebPlugin[] | null>(null);
  // Only the plugins whose switch differs from what the server has.
  const [changes, setChanges] = React.useState<Record<string, boolean>>({});
  const [saved, setSaved] = React.useState(false);
  const { busy, error, run } = useAction();
  const load = React.useEffectEvent(() =>
    run(async () => setPlugins(await apiService.getInstalledWebPlugins()))
  );

  React.useEffect(() => {
    void load();
  }, []);

  const toggle = ({ name, enabled }: InstalledWebPlugin, next: boolean) =>
    setChanges(({ [name]: _, ...others }) =>
      next === enabled ? others : { ...others, [name]: next }
    );

  const save = () =>
    run(async () => {
      for (const [name, enabled] of Object.entries(changes)) {
        const plugin = await apiService.setWebPluginEnabled(name, enabled);
        // Record each one as it is saved, so that a failure leaves only the rest to retry.
        setPlugins((current) =>
          (current ?? []).map((other) => (other.name === name ? plugin : other))
        );
        setChanges(({ [name]: _, ...others }) => others);
        setSaved(true);
      }
    });

  const changed = Object.keys(changes).length > 0;
  const reload = saved && !changed;

  return (
    <SettingsDialog
      actions={
        plugins?.length ? (
          <button
            className="new-chat-primary-button"
            disabled={busy || !(changed || saved)}
            onClick={reload ? reloadWithPlugins : () => void save()}
            type="button"
          >
            {reload ? 'Reload now' : 'Save'}
          </button>
        ) : null
      }
      closeLabel="Close web plugins"
      dismissLabel={changed ? 'Cancel' : 'Close'}
      error={error}
      initialFocus=".new-chat-secondary-button"
      onClose={onClose}
      returnFocusSelector=".sidebar-account-trigger, [data-testid='sidebar-web-plugins']"
      testId="web-plugins-dialog"
      title="Web plugins"
    >
      <p className="web-plugins-note">Changes apply to everyone on this server.</p>
      {plugins?.map((plugin) => (
        <label className="web-plugins-row" key={plugin.name}>
          <span className="web-plugins-copy">
            <span className="web-plugins-name">{plugin.name}</span>
            <span className="web-plugins-note">{describe(plugin)}</span>
            <span className="web-plugins-note">
              {plugin.source
                ? `From ${plugin.source.repo} at ${plugin.source.commit.slice(0, 7)}`
                : 'From a folder'}
            </span>
          </span>
          <input
            aria-label={plugin.name}
            checked={changes[plugin.name] ?? plugin.enabled}
            className="settings-switch"
            disabled={busy}
            onChange={(event) => toggle(plugin, event.target.checked)}
            // biome-ignore lint/a11y/useAriaPropsForRole: a checkbox reports its own checked state
            role="switch"
            type="checkbox"
          />
        </label>
      ))}
      {plugins?.length === 0 ? (
        <p className="web-plugins-empty">
          None installed. Add them with <code>kodelet plugin add owner/repo</code>.
        </p>
      ) : null}
      {!plugins && busy ? <p className="web-plugins-empty">Loading…</p> : null}
      <output className="web-plugins-note">
        {reload
          ? 'Saved. Reload to update this page. Other open pages will be asked to reload.'
          : ''}
      </output>
    </SettingsDialog>
  );
};

export default WebPluginsDialog;

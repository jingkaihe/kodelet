import type { PluginTheme } from './plugins/api';

export const THEMES = [
  {
    id: 'kodelet',
    label: 'Gruvbox light',
    background: '#faf8ef',
    surface: '#f8f5e9',
    foreground: '#3c3836',
  },
  {
    id: 'gruvbox-dark',
    label: 'Gruvbox dark',
    background: '#282828',
    surface: '#252525',
    foreground: '#ebdbb2',
  },
  {
    id: 'kodelet-classic',
    label: 'Classic light',
    background: '#faf9f5',
    surface: '#f4efe5',
    foreground: '#141413',
  },
] as const;

interface Palette {
  id: string;
  label: string;
  background: string;
  surface: string;
  foreground: string;
  base?: PluginTheme['base'];
  variables?: Record<string, string>;
}

export const THEME_STORAGE_KEY = 'kodelet.theme';
const PALETTE_KEY = 'kodelet.theme.palette';
const THEME_CHANGE_EVENT = 'kodelet:theme-change';
const SYSTEM_DARK_QUERY = '(prefers-color-scheme: dark)';
const system = { id: 'system', label: 'System' } as const;
const builtins: (Palette | typeof system)[] = [system, ...THEMES];
let options = builtins;
let plugins: RegisteredTheme[] | undefined;
let stylesheet: HTMLStyleElement | undefined;
let preference: string | null = null;
let active: Palette = THEMES[0];

export interface RegisteredTheme {
  palette: Palette;
  css?: string;
}

// Translucent utilities need RGB channels alongside the solid UI and terminal colors.
const colorTokens: Record<string, string[]> = {
  background: ['color-base-100', 'kodelet-light-rgb'],
  surface: ['color-base-200', 'kodelet-surface'],
  foreground: ['color-base-content', 'kodelet-dark-rgb', 'sidebar-surface-ink', 'tui-text'],
  accent: ['color-primary', 'kodelet-orange-rgb'],
  onAccent: ['color-primary-content', 'kodelet-on-accent'],
  link: ['kodelet-link'],
  muted: ['kodelet-muted', 'tui-muted'],
  elevated: ['kodelet-elevated'],
  border: ['kodelet-mid-gray-rgb', 'sidebar-stroke-strong'],
  selection: ['kodelet-light-gray-rgb'],
  success: ['kodelet-success', 'tui-green'],
  warning: ['kodelet-warning', 'tui-yellow'],
  error: ['kodelet-error', 'tui-red', 'color-error'],
};
const fontFallbacks: Record<string, string> = {
  mono: 'ui-monospace, monospace',
  body: 'Georgia, serif',
  heading: 'system-ui, sans-serif',
};

export function compileTheme({
  name: id,
  label,
  base,
  colors = {},
  fonts = {},
  css,
}: PluginTheme): RegisteredTheme {
  const parent = THEMES.find((theme) => theme.id === base);
  if (
    typeof id !== 'string' ||
    !/^[a-z][a-z0-9-]{0,63}$/.test(id) ||
    builtins.some((theme) => theme.id === id)
  ) {
    throw new Error(`Invalid or reserved theme name: ${id}`);
  }
  if (
    !parent ||
    typeof label !== 'string' ||
    !label.trim() ||
    /[\r\n]/.test(label) ||
    label.length > 60 ||
    (css !== undefined && typeof css !== 'string')
  ) {
    throw new Error(`Invalid base, label or stylesheet for theme ${id}`);
  }
  const variables: Record<string, string> = {};
  for (const [key, value] of Object.entries(colors)) {
    if (
      !Object.hasOwn(colorTokens, key) ||
      typeof value !== 'string' ||
      !/^#[0-9a-f]{6}$/i.test(value)
    ) {
      throw new Error(`Invalid theme color: ${key}`);
    }
    for (const name of colorTokens[key]) {
      variables[`--${name}`] = name.endsWith('-rgb')
        ? [1, 3, 5].map((offset) => Number.parseInt(value.slice(offset, offset + 2), 16)).join(' ')
        : value;
    }
  }
  if (colors.accent && !colors.link) variables['--kodelet-link'] = colors.accent;
  for (const [key, family] of Object.entries(fonts)) {
    if (
      !Object.hasOwn(fontFallbacks, key) ||
      typeof family !== 'string' ||
      !/^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,79}$/u.test(family)
    ) {
      throw new Error(`Invalid theme font: ${key}`);
    }
    variables[`--font-${key}`] = `"${family}", ${fontFallbacks[key]}`;
  }
  const palette = {
    id,
    label,
    base,
    variables,
    background: colors.background ?? parent.background,
    surface: colors.surface ?? parent.surface,
    foreground: colors.foreground ?? parent.foreground,
  };
  return { palette, css };
}

export const getThemeOptions = () => options;
export const getTheme = () => document.documentElement.dataset.themePreference ?? 'system';
export const getAppliedTheme = () => active;

function applyTheme(id?: string | null) {
  const selected = options.find((theme) => theme.id === id) ?? system;
  const root = document.documentElement;
  for (const name of Object.keys(active.variables ?? {})) root.style.removeProperty(name);
  active =
    'background' in selected
      ? selected
      : window.matchMedia(SYSTEM_DARK_QUERY).matches
        ? THEMES[1]
        : THEMES[0];
  root.dataset.themePreference = selected.id;
  root.dataset.theme = active.base ?? active.id;
  for (const [name, value] of Object.entries(active.variables ?? {}))
    root.style.setProperty(name, value);
  stylesheet?.remove();
  stylesheet = undefined;
  const css = plugins?.find(({ palette }) => palette === active)?.css;
  if (css) {
    stylesheet = document.createElement('style');
    stylesheet.textContent = css;
    document.head.append(stylesheet);
  }
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', active.background);
  window.dispatchEvent(new Event(THEME_CHANGE_EVENT));
}

export const setTheme = (id: string) => {
  applyTheme(id);
  preference = getTheme();
  try {
    if (active.base) localStorage.setItem(PALETTE_KEY, JSON.stringify(active));
    else localStorage.removeItem(PALETTE_KEY);
    localStorage.setItem(THEME_STORAGE_KEY, preference);
  } catch {
    // A blocked/full storage area must not prevent changing the current tab.
  }
};

export const subscribeTheme = (listener: () => void) => {
  window.addEventListener(THEME_CHANGE_EVENT, listener);
  return () => window.removeEventListener(THEME_CHANGE_EVENT, listener);
};

// Only the chosen palette is cached for index.html. Don't trust stale or
// corrupt browser storage to supply anything except theme variables.
function cachedPalette(storage: Storage, id: string | null) {
  const saved: Palette | null = JSON.parse(storage.getItem(PALETTE_KEY) ?? 'null');
  if (
    !saved ||
    !id ||
    saved.id !== id ||
    !THEMES.some((theme) => theme.id === saved.base) ||
    !saved.variables ||
    typeof saved.label !== 'string' ||
    typeof saved.background !== 'string' ||
    typeof saved.foreground !== 'string' ||
    typeof saved.surface !== 'string'
  ) {
    return;
  }
  if (
    Object.entries(saved.variables).every(
      ([name, value]) =>
        /^--[a-z0-9-]+$/.test(name) && typeof value === 'string' && !/[();\\]/.test(value)
    )
  ) {
    return saved;
  }
}

export function setPluginThemes(themes: RegisteredTheme[]) {
  plugins = themes;
  options = [...builtins, ...themes.map(({ palette }) => palette)];
  // Refresh a changed palette or clear a removed one, respecting picks made during activation.
  if (preference && !builtins.some(({ id }) => id === preference)) setTheme(preference);
  else applyTheme(preference);
  return () => {
    plugins = undefined;
    options = active.base ? [...builtins, active] : builtins;
    applyTheme(preference);
  };
}

export const isSafeMode = () =>
  new URLSearchParams(window.location.search).get('safe-mode') === '1';

/** Reloads the page with web plugins, leaving safe mode if it is on. */
export const reloadWithPlugins = () => {
  if (!isSafeMode()) {
    window.location.reload();
    return;
  }
  const url = new URL(window.location.href);
  url.searchParams.delete('safe-mode');
  window.location.assign(url);
};

export const initializeTheme = () => {
  const safeMode = isSafeMode();
  let storage: Storage | undefined;
  plugins = undefined;
  preference = null;
  try {
    storage = window.localStorage;
    preference = storage.getItem(THEME_STORAGE_KEY);
  } catch {
    // Browser storage is optional.
  }
  const restore = () => {
    if (!plugins) {
      options = builtins;
      try {
        const cached = !safeMode && storage && cachedPalette(storage, preference);
        if (cached) options = [...builtins, cached];
      } catch {
        // Ignore a damaged palette; plugin activation can still restore the preference.
      }
    }
    applyTheme(preference);
  };
  restore();
  const onStorage = (event: StorageEvent) => {
    if (event.storageArea !== storage) return;
    if (event.key === THEME_STORAGE_KEY || event.key === null) preference = event.newValue;
    else if (event.key !== PALETTE_KEY || plugins) return;
    restore();
  };
  const systemAppearance = window.matchMedia(SYSTEM_DARK_QUERY);
  const onSystemAppearanceChange = () => {
    if (getTheme() === 'system') applyTheme('system');
  };
  window.addEventListener('storage', onStorage);
  systemAppearance.addEventListener('change', onSystemAppearanceChange);
  return () => {
    stylesheet?.remove();
    window.removeEventListener('storage', onStorage);
    systemAppearance.removeEventListener('change', onSystemAppearanceChange);
  };
};

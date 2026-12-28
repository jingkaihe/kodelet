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

type Base = (typeof THEMES)[number]['id'];
export interface WebTheme {
  id: string;
  label: string;
  base: Base;
  colors?: Record<string, string>;
  fonts?: Partial<Record<'body' | 'heading' | 'mono', string>>;
}

interface Palette {
  id: string;
  label: string;
  background: string;
  surface: string;
  foreground: string;
  base?: Base;
  variables?: Record<string, string>;
}

export const THEME_STORAGE_KEY = 'kodelet.theme';
const PALETTE_KEY = 'kodelet.theme.palette';
const THEME_CHANGE_EVENT = 'kodelet:theme-change';
const SYSTEM_DARK_QUERY = '(prefers-color-scheme: dark)';
const system = { id: 'system', label: 'System' } as const;
let options: (Palette | typeof system)[] = [system, ...THEMES];
let active: Palette = THEMES[0];

// Some utilities use individual RGB channels for translucent colors. Keep
// these and DaisyUI's solid colors in step with the panel and terminal tokens.
function palette({ id, label, base, colors = {}, fonts = {} }: WebTheme): Palette {
  const parent = THEMES.find((theme) => theme.id === base) ?? THEMES[0];
  const variables: Record<string, string> = {};
  function color(value: string | undefined, ...names: string[]) {
    if (!value) return;
    for (const name of names) {
      variables[`--${name}`] = name.endsWith('-rgb')
        ? [1, 3, 5].map((offset) => Number.parseInt(value.slice(offset, offset + 2), 16)).join(' ')
        : value;
    }
  }
  color(colors.background, 'color-base-100', 'kodelet-light-rgb');
  color(colors.surface, 'color-base-200', 'kodelet-surface');
  color(
    colors.foreground,
    'color-base-content',
    'kodelet-dark-rgb',
    'sidebar-surface-ink',
    'tui-text'
  );
  color(colors.accent, 'color-primary', 'kodelet-orange-rgb');
  color(colors.onAccent, 'color-primary-content', 'kodelet-on-accent');
  color(colors.link ?? colors.accent, 'kodelet-link');
  color(colors.muted, 'kodelet-muted', 'tui-muted');
  color(colors.elevated, 'kodelet-elevated');
  color(colors.border, 'kodelet-mid-gray-rgb', 'sidebar-stroke-strong');
  color(colors.selection, 'kodelet-light-gray-rgb');
  color(colors.success, 'kodelet-success', 'tui-green');
  color(colors.warning, 'kodelet-warning', 'tui-yellow');
  color(colors.error, 'kodelet-error', 'tui-red', 'color-error');
  if (fonts.mono) variables['--font-mono'] = `"${fonts.mono}", ui-monospace, monospace`;
  if (fonts.body) variables['--font-body'] = `"${fonts.body}", Georgia, serif`;
  if (fonts.heading) variables['--font-heading'] = `"${fonts.heading}", system-ui, sans-serif`;
  return {
    id,
    label,
    base,
    variables,
    background: colors.background ?? parent.background,
    surface: colors.surface ?? parent.surface,
    foreground: colors.foreground ?? parent.foreground,
  };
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
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', active.background);
  window.dispatchEvent(new Event(THEME_CHANGE_EVENT));
}

export const setTheme = (id: string) => {
  applyTheme(id);
  try {
    if (active.base) localStorage.setItem(PALETTE_KEY, JSON.stringify(active));
    else localStorage.removeItem(PALETTE_KEY);
    localStorage.setItem(THEME_STORAGE_KEY, getTheme());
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

export const initializeTheme = (load?: () => Promise<WebTheme[]>) => {
  let saved: string | null = null;
  let storage: Storage | undefined;
  options = [system, ...THEMES];
  try {
    storage = window.localStorage;
    saved = storage.getItem(THEME_STORAGE_KEY);
    const cached = cachedPalette(storage, saved);
    if (cached) options.push(cached);
  } catch {
    // Use the default when browser storage is unavailable.
  }
  applyTheme(saved);

  let disposed = false;
  if (load) {
    void load()
      .then((themes) => {
        if (disposed) return;
        options = [system, ...THEMES, ...themes.map(palette)];
        // Reconcile removed/changed files, without overwriting a choice made
        // while the request was in flight or resetting a blocked-storage tab.
        const id = getTheme();
        if (active.base) {
          setTheme(id);
        } else if (
          id === 'system' &&
          saved &&
          storage?.getItem(THEME_STORAGE_KEY) === saved &&
          themes.some((theme) => theme.id === saved)
        ) {
          setTheme(saved);
        } else {
          window.dispatchEvent(new Event(THEME_CHANGE_EVENT));
        }
      })
      .catch(() => {
        /* Keep the cached palette if the daemon cannot be reached. */
      });
  }
  const onStorage = (event: StorageEvent) => {
    if (event.storageArea === storage && (event.key === THEME_STORAGE_KEY || event.key === null)) {
      applyTheme(event.newValue);
    }
  };
  const systemAppearance = window.matchMedia(SYSTEM_DARK_QUERY);
  const onSystemAppearanceChange = () => {
    if (getTheme() === 'system') applyTheme('system');
  };
  window.addEventListener('storage', onStorage);
  systemAppearance.addEventListener('change', onSystemAppearanceChange);
  return () => {
    disposed = true;
    window.removeEventListener('storage', onStorage);
    systemAppearance.removeEventListener('change', onSystemAppearanceChange);
  };
};

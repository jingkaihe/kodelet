import type { PanelTheme } from './panelHost';

export const readPanelTheme = (): PanelTheme => {
  const style = getComputedStyle(document.documentElement);
  const read = (name: string) => style.getPropertyValue(name).trim();
  const ink = read('--kodelet-dark-rgb');
  return {
    scheme: style.colorScheme,
    background: read('--kodelet-light') || read('--kodelet-surface'),
    surface: read('--kodelet-surface'),
    text: `rgb(${ink})`,
    muted: read('--kodelet-muted'),
    accent: read('--kodelet-link'),
    line: `rgb(${ink} / 0.14)`,
    // A panel cannot load Kodelet's own font, so name ones that systems have.
    font: `${read('--font-mono').split(',')[0]}, ui-monospace, Menlo, Consolas, monospace`,
  };
};

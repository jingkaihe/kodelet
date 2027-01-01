// Diagnostics for the standalone screenshots, not functional requirements.
// Measure the rendered DOM, not the presence of recommended class names.
import { colors } from '../lib/colors.mjs';

export const measureStyles = `
  ${colors}
  const sizes = [], ratios = [], heights = [];
  const faint = [];
  const controls = 'button, [role=button], select, input:not([type=checkbox], [type=radio], [type=range])';
  for (const e of all('body, body *').filter(visible)) {
    if (e.matches(controls)) heights.push(e.getBoundingClientRect().height);
    if (e.closest(':disabled, [aria-disabled=true]')) continue;
    const text = [...e.childNodes].filter(n => n.nodeType === Node.TEXT_NODE)
      .map(n => n.textContent).join('').trim();
    if (!text) continue;
    const style = getComputedStyle(e);
    const size = parseFloat(style.fontSize);
    sizes.push(size);
    let opacity = 1;
    for (let p = e; p; p = p.parentElement) opacity *= Number(getComputedStyle(p).opacity);
    const under = behind(e);
    const [r, g, b, a] = color(style.color);
    const ratio = contrast(over([r, g, b, a * opacity], under), under);
    ratios.push(ratio);
    const large = size >= 24 || (size >= 18.67 && Number(style.fontWeight) >= 700);
    if (ratio < (large ? 3 : 4.5)) faint.push(text.slice(0, 40));
  }
  const dark = getComputedStyle(document.documentElement).colorScheme === 'dark';
  const range = values => values.length ? [Math.min(...values), Math.max(...values)] : null;
  return {
    width: innerWidth, overflow: document.documentElement.scrollWidth > innerWidth + 1,
    fontPx: range(sizes), controlPx: range(heights), contrast: range(ratios), faint,
    wrongTheme: dark !== (light(behind(document.body)) < 0.45),
  };
`;

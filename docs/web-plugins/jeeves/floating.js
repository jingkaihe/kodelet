const margin = 12;
const minWidth = 360;
const minHeight = 360;
const clamp = (value, min, max) => Math.min(Math.max(value, min), max);

/** Leave 400px for the main chat when both fit. Otherwise slide over it. */
export function fitDock(saved, available) {
  const overlay = available < 400 + minWidth;
  const max = overlay ? available : available - 400;
  const min = Math.min(minWidth, max);
  const width = clamp(Number.isFinite(saved) ? saved : 440, min, max);
  return { width, min, max, overlay };
}

/** Fit the preference to this viewport without replacing it when the window shrinks. */
export function fitBox(saved, { innerWidth, innerHeight }) {
  const right = innerWidth - margin;
  const bottom = innerHeight - margin;
  const valid = ['left', 'top', 'width', 'height'].every((key) => Number.isFinite(saved?.[key]));
  // Leave room for the tab strip and workspace tools.
  const box = valid ? saved : { left: innerWidth - 440 - 64, top: 64, width: 440, height: 620 };
  const width = clamp(box.width, minWidth, right - margin);
  const height = clamp(box.height, minHeight, bottom - margin);
  const left = clamp(box.left, margin, right - width);
  const top = clamp(box.top, margin, bottom - height);
  return { left, top, width, height };
}

/** The sides and corners share the same limits. Keep the opposite side fixed. */
export function adjustBox(box, edge, dx, dy, viewport) {
  const { left, top, width, height } = box;
  if (edge === 'move') return fitBox({ ...box, left: left + dx, top: top + dy }, viewport);
  const right = left + width;
  const bottom = top + height;
  const next = { ...box };
  if (edge.includes('w')) {
    next.width = clamp(width - dx, minWidth, right - margin);
    next.left = right - next.width;
  } else if (edge.includes('e')) {
    next.width = clamp(width + dx, minWidth, viewport.innerWidth - margin - left);
  }
  if (edge.includes('n')) {
    next.height = clamp(height - dy, minHeight, bottom - margin);
    next.top = bottom - next.height;
  } else if (edge.includes('s')) {
    next.height = clamp(height + dy, minHeight, viewport.innerHeight - margin - top);
  }
  return next;
}

/** Home and End mean minimum and maximum size, as on the workspace separator. */
export function edgeRange(box, edge, viewport) {
  const vertical = edge === 'e' || edge === 'w';
  const dimension = vertical ? 'width' : 'height';
  const outward = edge === 'w' || edge === 'n' ? -Infinity : Infinity;
  const limit = (delta) => adjustBox(box, edge, delta, delta, viewport)[dimension];
  return { vertical, min: limit(-outward), max: limit(outward), value: box[dimension] };
}

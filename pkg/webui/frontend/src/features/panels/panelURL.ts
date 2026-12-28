/** A stable deep link to the project panel, optionally focused on one item. */
export function panelURL(projectId: string, name: string, item?: string) {
  const path = `/projects/${encodeURIComponent(projectId)}/panels/${encodeURIComponent(name)}`;
  return item ? `${path}?${new URLSearchParams({ item })}` : path;
}

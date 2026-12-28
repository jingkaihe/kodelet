import { List } from 'lucide-react';
import { type MouseEvent, useRef, useState } from 'react';
import { panelURL } from '../../features/panels/panelURL';
import { useProjectWatch } from '../../features/panels/useProjectWatch';
import apiService from '../../services/api';
import type { ProjectSidebarSection } from '../../types';

export interface ProjectSectionsProps {
  projectId: string;
  /** Return true if this chat can open the panel in its own workspace. */
  onSelectPanel: (id: string, item?: string) => boolean;
}

// Only mounted for an expanded project. Even when the chat uses another
// runner, the daemon can still supply the saved sections and the items.
export function ProjectSidebarSections({ projectId, onSelectPanel }: ProjectSectionsProps) {
  const [sections, setSections] = useState<ProjectSidebarSection[]>();
  const revision = useRef(0);
  useProjectWatch(
    projectId,
    async (notice) => {
      if (
        notice?.collections &&
        !notice.panels &&
        sections &&
        !sections.some(({ collection }) => notice.collections?.includes(collection))
      )
        return;
      const request = ++revision.current;
      const next = await apiService.getProjectSidebar(projectId);
      if (request === revision.current) setSections(next);
    },
    { onError: () => setSections(undefined) }
  );

  return sections?.map(({ panelId, panelName, title, rows }) => {
    const link = (item?: string) => ({
      href: panelURL(projectId, panelName, item),
      target: '_blank',
      rel: 'noopener noreferrer',
      onClick: (event: MouseEvent<HTMLAnchorElement>) => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        if (onSelectPanel(panelId, item)) event.preventDefault();
      },
    });
    return (
      <section
        key={panelId}
        aria-label={title}
        className="mb-1 ml-6 mt-1 min-w-0 font-heading text-[0.8125rem]"
      >
        <a
          {...link()}
          className="flex min-w-0 items-center gap-1.5 rounded px-2 py-1 font-medium text-[var(--sidebar-surface-muted)] hover:bg-kodelet-dark/5"
        >
          <List aria-hidden="true" size={14} className="shrink-0" />
          <span className="truncate">{title}</span>
        </a>
        {rows.map(({ id, label }) => (
          <a
            {...link(id)}
            key={id}
            title={label}
            className="block truncate rounded py-1 pl-7 pr-2 text-[var(--sidebar-surface-ink)] hover:bg-kodelet-dark/5 hover:text-[var(--kodelet-link)]"
          >
            {label}
          </a>
        ))}
      </section>
    );
  });
}

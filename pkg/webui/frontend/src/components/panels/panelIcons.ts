import {
  CalendarDays,
  ChartColumn,
  Code,
  Columns3,
  Database,
  FileText,
  FlaskConical,
  GanttChart,
  Image,
  LayoutDashboard,
  List,
  ListChecks,
  type LucideIcon,
  Map as MapIcon,
  StickyNote,
  Table,
  Workflow,
} from 'lucide-react';

/** The icons a panel can have; see PanelIcons in pkg/projects/panels.go. */
export const PANEL_ICONS: Record<string, LucideIcon> = {
  board: Columns3,
  calendar: CalendarDays,
  chart: ChartColumn,
  checklist: ListChecks,
  code: Code,
  database: Database,
  diagram: Workflow,
  document: FileText,
  flask: FlaskConical,
  image: Image,
  list: List,
  map: MapIcon,
  note: StickyNote,
  panel: LayoutDashboard,
  table: Table,
  timeline: GanttChart,
};

export const panelIcon = (name?: string): LucideIcon => PANEL_ICONS[name ?? ''] ?? LayoutDashboard;

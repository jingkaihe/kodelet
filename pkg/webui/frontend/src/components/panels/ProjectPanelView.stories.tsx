import type { Meta, StoryObj } from '@storybook/react-vite';
import { MemoryRouter } from 'react-router';
import { fn, spyOn } from 'storybook/test';
import apiService from '../../services/api';
import { sampleProjectPanels, sampleProjects } from '../../stories/fixtures';
import ProjectPanelView from './ProjectPanelView';

/** Stands in for a panel's document, which the daemon serves with the bridge added. */
const samplePage = `data:text/html,${encodeURIComponent(`
  <style>body { margin: 0; padding: 16px; font: 13px/1.6 ui-monospace, monospace; background: #faf8ef; color: #3c3836 }</style>
  <h3>To do</h3><label><input type="checkbox"> Add the Apple Pay button</label>
  <h3>Done</h3><label><input type="checkbox" checked> Register the merchant ID</label>
  <script>parent.postMessage({ kodelet: 'ready' }, '*')</script>
`)}`;
const [board, timeline] = sampleProjectPanels.map((panel) => ({ ...panel, document: samplePage }));

const meta = {
  title: 'Panels/ProjectPanelView',
  component: ProjectPanelView,
  parameters: { layout: 'fullscreen' },
  args: { panel: board, project: sampleProjects[0], onSettings: fn() },
  decorators: [
    (Story) => (
      <MemoryRouter>
        <div className="flex h-dvh max-w-xl">
          <Story />
        </div>
      </MemoryRouter>
    ),
  ],
  beforeEach: () => {
    const watch = spyOn(apiService, 'watchProject').mockReturnValue(new Promise(() => {}));
    return () => watch.mockRestore();
  },
} satisfies Meta<typeof ProjectPanelView>;

export default meta;

type Story = StoryObj<typeof meta>;

export const Panel: Story = {};

/** A panel reaches no site until the user allows it. */
export const AsksForSites: Story = { args: { panel: timeline } };

import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn, spyOn } from 'storybook/test';
import apiService from '../../services/api';
import type { InstalledWebPlugin } from '../../types';
import WebPluginsDialog from './WebPluginsDialog';

const installed: InstalledWebPlugin[] = [
  { name: 'hedgerow', enabled: false },
  {
    name: 'jeeves',
    enabled: true,
    service: { transport: 'stdio' },
    source: { repo: 'jingkaihe/web-plugins', commit: 'c'.repeat(40) },
  },
];

const meta = {
  title: 'Chat/WebPluginsDialog',
  component: WebPluginsDialog,
  parameters: { layout: 'fullscreen' },
  args: { onClose: fn() },
  beforeEach: () => {
    const mocks = [
      spyOn(apiService, 'getInstalledWebPlugins').mockResolvedValue(installed),
      spyOn(apiService, 'setWebPluginEnabled').mockResolvedValue(undefined),
    ];
    return () => {
      for (const mock of mocks) mock.mockRestore();
    };
  },
} satisfies Meta<typeof WebPluginsDialog>;

export default meta;

type Story = StoryObj<typeof meta>;

export const Installed: Story = {};

import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ITerminalOptions } from 'ghostty-web';
import type { ComponentProps } from 'react';
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import foundationCSS from '../../styles/foundation.css?raw';
import { initializeTheme, setTheme, THEME_STORAGE_KEY, THEMES } from '../../theme';
import TerminalModal from './TerminalModal';
import {
  clearTerminalPopOutRecord,
  getTerminalPopOutWindowName,
  isTerminalPopOutMessage,
  readTerminalPopOutRecordForTarget,
  TERMINAL_POP_OUT_RELOAD_GRACE_PERIOD,
  TERMINAL_POP_OUT_STORAGE_KEY,
  type TerminalPopOutRecord,
  writeTerminalPopOutRecord,
} from './terminalPopOut';

const { MockFitAddon, MockGhosttyLoad, MockTerminal, createTerminalWebSocketMock } = vi.hoisted(
  () => {
    class HoistedMockFitAddon {
      fit = vi.fn();
      proposeDimensions = vi.fn(() => ({ cols: 80, rows: 24 }));
    }

    type MockDataHandler = (data: string) => void;
    type MockResizeHandler = (size: { rows: number; cols: number }) => void;
    type MockReadResponse = () => string | null;

    class HoistedMockTerminal {
      static instances: HoistedMockTerminal[] = [];

      rows = 24;
      cols = 80;
      write = vi.fn((_: Uint8Array, callback?: () => void) => {
        this.dataHandler?.('parser-response');
        callback?.();
      });
      writeln = vi.fn();
      loadAddon = vi.fn();
      open = vi.fn();
      focus = vi.fn();
      input = vi.fn((data: string, wasUserInput = false) => {
        if (wasUserInput) {
          this.dataHandler?.(data);
        }
      });
      getMode = vi.fn(() => false);
      scrollLines = vi.fn();
      resize = vi.fn((cols: number, rows: number) => {
        this.cols = cols;
        this.rows = rows;
      });
      dispose = vi.fn();
      attachCustomKeyEventHandler = vi.fn((handler: (event: KeyboardEvent) => boolean) => {
        this.customKeyEventHandler = handler;
      });
      attachCustomWheelEventHandler = vi.fn((handler: (event: WheelEvent) => boolean) => {
        this.customWheelEventHandler = handler;
      });
      hasSelection = vi.fn(() => false);
      renderer = {
        getCanvas: vi.fn(() => ({
          getBoundingClientRect: () => ({
            bottom: 505,
            height: 500,
            left: 5,
            right: 805,
            top: 5,
            width: 800,
            x: 5,
            y: 5,
            toJSON: () => ({}),
          }),
        })),
        getMetrics: vi.fn(() => ({ width: 10, height: 20, baseline: 16 })),
        remeasureFont: vi.fn(),
      };
      wasmTerm = {
        getMode: vi.fn(() => true),
        hasMouseTracking: vi.fn(() => true),
        isAlternateScreen: vi.fn(() => true),
        readResponse: vi.fn<MockReadResponse>(() => null),
      };

      private dataHandler?: MockDataHandler;
      private resizeHandler?: MockResizeHandler;
      private customKeyEventHandler?: (event: KeyboardEvent) => boolean;
      private customWheelEventHandler?: (event: WheelEvent) => boolean;

      constructor(public options: ITerminalOptions) {
        HoistedMockTerminal.instances.push(this);
      }

      onData(handler: MockDataHandler) {
        this.dataHandler = handler;
        return { dispose: vi.fn() };
      }

      onResize(handler: MockResizeHandler) {
        this.resizeHandler = handler;
        return { dispose: vi.fn() };
      }

      emitData(data: string) {
        this.dataHandler?.(data);
      }

      emitResize(rows: number, cols: number) {
        this.resizeHandler?.({ rows, cols });
      }

      handleKey(event: KeyboardEvent) {
        return this.customKeyEventHandler?.(event);
      }

      handleWheel(event: WheelEvent) {
        return this.customWheelEventHandler?.(event);
      }
    }

    return {
      MockFitAddon: HoistedMockFitAddon,
      MockGhosttyLoad: vi.fn(() => Promise.resolve({})),
      MockTerminal: HoistedMockTerminal,
      createTerminalWebSocketMock: vi.fn(),
    };
  }
);

const closeTerminalMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));

vi.mock('../../services/api', () => ({
  default: {
    createTerminalWebSocket: createTerminalWebSocketMock,
    closeTerminal: closeTerminalMock,
  },
}));

vi.mock('ghostty-web', () => ({
  Terminal: MockTerminal,
  FitAddon: MockFitAddon,
  Ghostty: {
    load: MockGhosttyLoad,
  },
}));

class MockWebSocket extends EventTarget {
  readyState: number = WebSocket.OPEN;
  binaryType = 'blob';
  send = vi.fn();
  close = vi.fn();

  emit(event: Event) {
    act(() => {
      this.dispatchEvent(event);
    });
  }

  message(payload: object) {
    const data = payload instanceof ArrayBuffer ? payload : JSON.stringify(payload);
    this.emit(new MessageEvent('message', { data }));
  }

  output(text: string) {
    this.message(terminalBytes(text).buffer);
  }
}

// Use this realm's ArrayBuffer, not the Node TextEncoder's buffer.
const terminalBytes = (text: string) => new Uint8Array(new TextEncoder().encode(text));
const localTarget = { kind: 'local', cwd: '/tmp/project' } as const;
const runner = { kind: 'runner', runnerId: 'runner-1', conversationId: 'conv-a' } as const;
const runnerTarget = { ...runner, cwd: '/runner/project' } as const;
const readyEvent = (cwd: string) => ({ type: 'ready', cwd, name: 'bash', git: false, pid: 123 });
const sockets: MockWebSocket[] = [];
const localPopOutURL = 'http://localhost:3000/terminal?cwd=%2Ftmp%2Fproject';
const popOutFeatures = 'popup=yes,width=1120,height=760,resizable=yes,scrollbars=no';

const popOutWindow = (href: string) => {
  const popup = { closed: false, focus: vi.fn(), location: { href } };
  onTestFinished(() => {
    popup.closed = true;
  });
  return popup;
};

const firstSession = async () => {
  await waitFor(() => expect(sockets).toHaveLength(1));
  expect(MockTerminal.instances).toHaveLength(1);
  return { terminal: MockTerminal.instances[0], socket: sockets[0] };
};

const openTerminal = async (props: Partial<ComponentProps<typeof TerminalModal>> = {}) => {
  const view = render(<TerminalModal open target={localTarget} {...props} />);
  return { ...view, ...(await firstSession()) };
};

describe('TerminalModal', () => {
  beforeEach(() => {
    MockTerminal.instances = [];
    MockGhosttyLoad.mockClear();
    sockets.length = 0;
    createTerminalWebSocketMock.mockReset().mockImplementation(() => {
      const socket = new MockWebSocket();
      sockets.push(socket);
      return socket;
    });
    closeTerminalMock.mockClear();
    window.localStorage.removeItem(TERMINAL_POP_OUT_STORAGE_KEY);
    for (const key of Object.keys(window.localStorage)) {
      if (key.startsWith('kodelet.terminal.tabs.v1:')) window.localStorage.removeItem(key);
    }
    window.sessionStorage.clear();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  describe('theme integration', () => {
    let stylesheet: HTMLStyleElement;
    let cleanupTheme: () => void;
    let systemAppearance: MediaQueryList;

    beforeEach(() => {
      stylesheet = document.createElement('style');
      stylesheet.textContent = foundationCSS;
      document.head.append(stylesheet);
      // JSDOM exposes custom properties but does not resolve var() references.
      const getComputedStyle = window.getComputedStyle.bind(window);
      vi.spyOn(window, 'getComputedStyle').mockImplementation((element) => {
        const styles = getComputedStyle(element);
        if (element === document.documentElement) {
          const getPropertyValue = styles.getPropertyValue.bind(styles);
          const resolve = (token: string): string =>
            getPropertyValue(token).replace(/var\((--[\w-]+)\)/g, (_, name) => resolve(name));
          styles.getPropertyValue = resolve;
        }
        return styles;
      });
      systemAppearance = Object.assign(new EventTarget(), {
        matches: false,
        media: '(prefers-color-scheme: dark)',
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
      });
      vi.spyOn(window, 'matchMedia').mockReturnValue(systemAppearance);
      localStorage.removeItem(THEME_STORAGE_KEY);
      cleanupTheme = initializeTheme();
    });

    afterEach(() => {
      cleanupTheme();
      stylesheet.remove();
      localStorage.removeItem(THEME_STORAGE_KEY);
      document.documentElement.dataset.theme = 'kodelet';
      delete document.documentElement.dataset.themePreference;
    });

    it('replays the terminal for an override of the same base theme', async () => {
      cleanupTheme();
      cleanupTheme = initializeTheme(async () => [
        {
          id: 'forest',
          label: 'Forest',
          base: 'gruvbox-dark',
          colors: { background: '#1b2420', foreground: '#c1e1e0' },
          fonts: { mono: 'Menlo' },
        },
      ]);
      await Promise.resolve();
      setTheme('gruvbox-dark');
      await openTerminal();
      act(() => setTheme('forest'));
      await waitFor(() => expect(MockTerminal.instances).toHaveLength(2));
      expect(MockTerminal.instances[1].options.theme).toMatchObject({
        background: '#1b2420',
        foreground: '#c1e1e0',
      });
      expect(MockTerminal.instances[1].options.fontFamily).toContain('Menlo');
      act(() => setTheme('system'));
    });

    it.each(THEMES)('opens with the complete $label palette and existing mono font', async ({
      id,
      background,
      foreground,
    }) => {
      setTheme(id);
      const { terminal } = await openTerminal();
      const { options } = terminal;
      expect(MockGhosttyLoad).toHaveBeenCalledOnce();
      expect(options.ghostty).toBe(await MockGhosttyLoad.mock.results[0].value);
      expect(options.theme).toMatchObject({
        background,
        foreground,
        cursor: foreground,
        cursorAccent: background,
        selectionForeground: foreground,
      });
      expect(Object.keys(options.theme ?? {})).toHaveLength(22);
      for (const color of Object.values(options.theme ?? {})) {
        expect(color).toMatch(/^#[\da-f]{6}$/);
      }
      expect(options.fontFamily).toBe('"JetBrains Mono", "SFMono-Regular", Consolas, monospace');
      expect(options.fontSize).toBe(13);
    });

    it.each([
      localTarget,
      runner,
    ])('replays the same $kind PTY with fresh WASM for each palette without rewriting truecolor output', async (target) => {
      await openTerminal({ target });
      // Explicit RGB that coincides with the initial default foreground must be replayed unchanged.
      const output = terminalBytes('\x1b[38;2;60;56;54mtruecolor\x1b[0m\r\n');
      for (const [index, { id, background, foreground }] of [
        THEMES[1],
        THEMES[2],
        THEMES[0],
      ].entries()) {
        const previousTerminal = MockTerminal.instances[index];
        act(() => setTheme(id));
        await waitFor(() => expect(MockTerminal.instances).toHaveLength(index + 2));
        const terminal = MockTerminal.instances[index + 1];
        const socket = sockets[index + 1];
        expect(MockGhosttyLoad).toHaveBeenCalledTimes(index + 2);
        expect(terminal.options.ghostty).toBe(await MockGhosttyLoad.mock.results[index + 1].value);
        expect(terminal.options.ghostty).not.toBe(previousTerminal.options.ghostty);
        expect(previousTerminal.dispose).toHaveBeenCalledOnce();
        expect(sockets[index].close).toHaveBeenCalledOnce();
        expect(terminal.options.theme).toMatchObject({ background, foreground });
        expect(createTerminalWebSocketMock).toHaveBeenLastCalledWith({
          target,
          rows: 23,
          cols: 80,
        });
        socket.message(output.buffer);
        terminal.emitData('ignored-during-replay');
        sockets[index].message({ type: 'exit', code: 7 });
        expect(terminal.write).toHaveBeenCalledWith(output, expect.any(Function));
        expect(socket.send).not.toHaveBeenCalledWith(
          JSON.stringify({ type: 'input', data: 'parser-response' })
        );
        expect(socket.send).not.toHaveBeenCalledWith(
          JSON.stringify({ type: 'input', data: 'ignored-during-replay' })
        );
        expect(terminal.writeln).not.toHaveBeenCalled();
        socket.message({ type: 'replay-complete' });
        terminal.emitData('ls\n');
        expect(socket.send).toHaveBeenCalledWith(JSON.stringify({ type: 'input', data: 'ls\n' }));
      }
      expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(4);
    });

    it('rebuilds for resolved system and cross-window theme changes but not equivalent preferences', async () => {
      await openTerminal();
      act(() => setTheme('kodelet'));
      act(() => setTheme('system'));
      expect(MockTerminal.instances).toHaveLength(1);
      act(() => {
        Object.defineProperty(systemAppearance, 'matches', { value: true, configurable: true });
        systemAppearance.dispatchEvent(new Event('change'));
      });
      await waitFor(() => expect(MockTerminal.instances).toHaveLength(2));
      expect(MockTerminal.instances[1].options.theme?.background).toBe(THEMES[1].background);
      const storageChange = (newValue: string | null) => {
        const event = new StorageEvent('storage', {
          key: THEME_STORAGE_KEY,
          newValue,
          storageArea: localStorage,
        });
        act(() => window.dispatchEvent(event));
      };
      storageChange('kodelet-classic');
      await waitFor(() => expect(MockTerminal.instances).toHaveLength(3));
      expect(MockTerminal.instances[2].options.theme?.background).toBe(THEMES[2].background);
      storageChange(null);
      await waitFor(() => expect(MockTerminal.instances).toHaveLength(4));
      expect(MockTerminal.instances[3].options.theme?.background).toBe(THEMES[1].background);
      expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(4);
    });

    it.each([
      'close',
      'unmount',
    ])('does not reopen a terminal after %s and cleans up subscriptions on unmount', async (action) => {
      const removeListener = vi.spyOn(window, 'removeEventListener');
      const { rerender, unmount, terminal } = await openTerminal();
      if (action === 'close') {
        rerender(<TerminalModal open={false} target={localTarget} />);
      } else {
        unmount();
      }
      act(() => setTheme('gruvbox-dark'));
      expect(terminal.dispose).toHaveBeenCalledOnce();
      expect(MockTerminal.instances).toHaveLength(1);
      expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(1);
      expect(terminal.options.theme?.background).toBe(THEMES[0].background);
      unmount();
      expect(removeListener).toHaveBeenCalledWith('kodelet:theme-change', expect.any(Function));
    });
  });

  it('reserves a bottom row and forwards terminal resize events to the PTY', async () => {
    const { terminal, socket } = await openTerminal();
    expect(terminal.resize).toHaveBeenCalledWith(80, 23);
    terminal.emitResize(35, 100);
    expect(socket.send).toHaveBeenCalledWith(
      JSON.stringify({ type: 'resize', rows: 35, cols: 100 })
    );
  });

  it('suppresses parser-generated input until replay completes', async () => {
    render(<TerminalModal open target={localTarget} />);
    expect(screen.getByRole('status')).toHaveTextContent(/^Connecting$/);
    const { terminal, socket } = await firstSession();
    socket.emit(new Event('open'));
    socket.message(readyEvent(localTarget.cwd));
    socket.message(new ArrayBuffer(8));

    expect(socket.send).not.toHaveBeenCalledWith(
      JSON.stringify({ type: 'input', data: 'parser-response' })
    );
    expect(screen.getByRole('status')).toHaveTextContent(/^Connecting$/);
    expect(screen.queryByText('Restoring session…')).not.toBeInTheDocument();

    socket.message({ type: 'replay-complete' });
    terminal.emitData('ls\n');
    expect(socket.send).toHaveBeenCalledWith(JSON.stringify({ type: 'input', data: 'ls\n' }));
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(screen.getByTestId('terminal-host')).not.toHaveAttribute('aria-busy');
  });

  it.each([
    { target: localTarget, allowPopOut: true },
    { target: localTarget, allowPopOut: false },
    { target: runner, allowPopOut: true },
  ])('sends on-screen keys through the $target.kind terminal input path (pop-out allowed: $allowPopOut)', async ({
    target,
    allowPopOut,
  }) => {
    const { terminal, socket } = await openTerminal({ target, allowPopOut });
    socket.message({ type: 'replay-complete' });
    terminal.focus.mockClear();
    // The explicit Ctrl+C button interrupts even when there is a text selection.
    terminal.hasSelection.mockReturnValue(true);
    fireEvent.click(screen.getByRole('button', { name: /More keys/i }));

    // TerminalModalFrame covers every mapping; exercise both key rows through the PTY here.
    for (const [name, data] of [
      ['Ctrl+C', '\x03'],
      ['Ctrl+R', '\x12'],
    ]) {
      socket.send.mockClear();
      terminal.input.mockClear();
      fireEvent.click(screen.getByRole('button', { name }));
      expect(terminal.input).toHaveBeenCalledExactlyOnceWith(data, true);
      expect(socket.send).toHaveBeenCalledExactlyOnceWith(JSON.stringify({ type: 'input', data }));
    }
    expect(terminal.focus).not.toHaveBeenCalled();
  });

  it('encodes arrow buttons using the current application cursor mode', async () => {
    const { terminal, socket } = await openTerminal();
    socket.message({ type: 'replay-complete' });

    for (const applicationMode of [false, true, false]) {
      terminal.getMode.mockReturnValue(applicationMode);
      for (const [name, direction] of [
        [/Arrow up/i, 'A'],
        [/Arrow down/i, 'B'],
        [/Arrow right/i, 'C'],
        [/Arrow left/i, 'D'],
      ] as const) {
        socket.send.mockClear();
        fireEvent.click(screen.getByRole('button', { name }));
        expect(terminal.getMode).toHaveBeenLastCalledWith(1, false);
        expect(socket.send).toHaveBeenCalledExactlyOnceWith(
          JSON.stringify({ type: 'input', data: `\x1b${applicationMode ? 'O' : '['}${direction}` })
        );
      }
    }
  });

  it('keeps keys disabled until replay output has finished rendering', async () => {
    render(<TerminalModal open target={localTarget} />);
    const interrupt = screen.getByRole('button', { name: /^Ctrl\+C/ });
    expect(interrupt).toBeDisabled();
    const { terminal, socket } = await firstSession();
    let finishWrite: (() => void) | undefined;
    terminal.write.mockImplementation((_: Uint8Array, callback?: () => void) => {
      finishWrite = callback;
    });

    socket.message(new ArrayBuffer(8));
    socket.message({ type: 'replay-complete' });
    expect(interrupt).toBeDisabled();
    fireEvent.click(interrupt);
    expect(terminal.input).not.toHaveBeenCalled();
    act(() => finishWrite?.());
    expect(interrupt).toBeEnabled();
    fireEvent.click(interrupt);
    expect(socket.send).toHaveBeenCalledWith(JSON.stringify({ type: 'input', data: '\x03' }));
  });

  it.each(['close', 'error', 'exit'])('disables keys after terminal %s', async (event) => {
    const { terminal, socket } = await openTerminal();
    socket.message({ type: 'replay-complete' });
    const interrupt = screen.getByRole('button', { name: /^Ctrl\+C/ });
    expect(interrupt).toBeEnabled();

    if (event === 'exit') socket.message({ type: 'exit', code: 0 });
    else socket.emit(new Event(event));
    expect(interrupt).toBeDisabled();
    fireEvent.click(interrupt);
    expect(terminal.input).not.toHaveBeenCalled();
  });

  it('does not send keys when the socket closes before the UI updates', async () => {
    const { terminal, socket } = await openTerminal();
    socket.message({ type: 'replay-complete' });

    socket.readyState = WebSocket.CLOSED;
    fireEvent.click(screen.getByRole('button', { name: /^Ctrl\+C/ }));
    expect(terminal.input).not.toHaveBeenCalled();
  });

  it('drains every terminal response generated by a PTY output chunk', async () => {
    const { terminal, socket } = await openTerminal();
    terminal.write.mockImplementation((_: Uint8Array, callback?: () => void) => {
      callback?.();
    });
    terminal.wasmTerm.readResponse
      .mockReturnValueOnce('\x1b[1;1R')
      .mockReturnValueOnce('\x1b]4;0;rgb:00/00/00\x1b\\')
      .mockReturnValueOnce(null);

    socket.message({ type: 'replay-complete' });
    socket.message(new ArrayBuffer(8));

    expect(socket.send).toHaveBeenCalledWith(JSON.stringify({ type: 'input', data: '\x1b[1;1R' }));
    expect(socket.send).toHaveBeenCalledWith(
      JSON.stringify({ type: 'input', data: '\x1b]4;0;rgb:00/00/00\x1b\\' })
    );
  });

  it('opens a conversation-scoped remote pop-out using its resolved directory', async () => {
    const target = { ...runner, conversationId: 'conv-123' };
    const openSpy = vi.spyOn(window, 'open').mockReturnValue(null);
    writeTerminalPopOutRecord({
      id: 'local-pop-out',
      target: { kind: 'local', cwd: '/runner/project' },
      state: 'active',
      updatedAt: Date.now(),
    });

    const { socket } = await openTerminal({ target });
    expect(createTerminalWebSocketMock).toHaveBeenCalledWith({ target, rows: 23, cols: 80 });
    socket.message(readyEvent('/runner/project'));
    expect(createTerminalWebSocketMock).toHaveBeenCalledOnce();
    fireEvent.click(screen.getByRole('button', { name: 'Open terminal in new window' }));

    expect(openSpy).toHaveBeenCalledWith(
      'http://localhost:3000/terminal?runnerId=runner-1&conversationId=conv-123&cwd=%2Frunner%2Fproject',
      'kodelet-terminal-runner%3Arunner-1%3Aconversation%3Aconv-123%3Acwd%3A%2Frunner%2Fproject',
      popOutFeatures
    );
  });

  it.each([
    {
      name: 'same conversation and directory',
      cwd: '/runner/project',
      conversationId: 'conv-a',
      connections: 1,
    },
    {
      name: 'different conversation in the same directory',
      cwd: '/runner/project',
      conversationId: 'conv-b',
      connections: 2,
    },
    { name: 'different directory', cwd: '/runner/other', conversationId: 'conv-a', connections: 2 },
  ])('reattaches only when the terminal identity changes: $name', async ({
    cwd,
    conversationId,
    connections,
  }) => {
    const nextTarget = { ...runnerTarget, conversationId, cwd };
    const { rerender, socket, terminal } = await openTerminal({ target: runnerTarget });
    rerender(<TerminalModal open target={nextTarget} />);

    await act(async () => Promise.resolve());
    expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(connections);
    expect(createTerminalWebSocketMock).toHaveBeenLastCalledWith({
      target: nextTarget,
      rows: 23,
      cols: 80,
    });
    expect(socket.close).toHaveBeenCalledTimes(connections - 1);
    expect(terminal.dispose).toHaveBeenCalledTimes(connections - 1);
  });

  it('ignores legacy directory-scoped storage and broadcasts without conversation identity', () => {
    const record = {
      id: 'legacy-runner-pop-out',
      target: runnerTarget,
      state: 'active',
      updatedAt: Date.now(),
    };
    window.localStorage.setItem(
      TERMINAL_POP_OUT_STORAGE_KEY,
      JSON.stringify({ version: 2, records: [record] })
    );
    expect(readTerminalPopOutRecordForTarget(record.target)).toBeNull();
    expect(window.localStorage.getItem(TERMINAL_POP_OUT_STORAGE_KEY)).toBeNull();
    const target = { ...record.target, conversationId: undefined };
    expect(isTerminalPopOutMessage({ type: 'active', record: { ...record, target } })).toBe(false);
    expect(isTerminalPopOutMessage({ type: 'closing', id: record.id, target })).toBe(false);
  });

  it('uses the runner-resolved directory for pop-out handoff and reattachment', async () => {
    const onReady = vi.fn();
    const canonicalTarget = { ...runnerTarget, conversationId: 'saved' };
    writeTerminalPopOutRecord({
      id: 'canonical-pop-out',
      target: canonicalTarget,
      state: 'active',
      updatedAt: Date.now(),
    });
    const { socket } = await openTerminal({
      onReady,
      target: { ...canonicalTarget, cwd: '../project' },
    });
    expect(screen.queryByText('Terminal is open in the pop-out')).not.toBeInTheDocument();
    const ready = readyEvent(canonicalTarget.cwd);
    socket.message(ready);

    expect(onReady).toHaveBeenCalledExactlyOnceWith(ready);
    expect(screen.getByText('Terminal is open in the pop-out')).toBeInTheDocument();
    expect(socket.close).toHaveBeenCalledOnce();
    expect(createTerminalWebSocketMock).toHaveBeenCalledOnce();

    clearTerminalPopOutRecord('canonical-pop-out');
    act(() => window.dispatchEvent(new Event('focus')));
    await waitFor(() => expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(2));
    expect(createTerminalWebSocketMock).toHaveBeenLastCalledWith({
      target: canonicalTarget,
      rows: 23,
      cols: 80,
    });
  });

  it.each([
    { runnerId: 'runner-1', conversationId: 'conv-a', cwd: '/runner/project', shared: true },
    { runnerId: 'runner-1', conversationId: 'conv-b', cwd: '/runner/project', shared: false },
    { runnerId: 'runner-1', conversationId: 'conv-a', cwd: '/runner/other', shared: false },
    { runnerId: 'runner-2', conversationId: 'conv-a', cwd: '/runner/project', shared: false },
  ])('shares pop-outs only with matching identity ($runnerId, $conversationId, $cwd)', async ({
    runnerId,
    conversationId,
    cwd,
    shared,
  }) => {
    writeTerminalPopOutRecord({
      id: 'runner-pop-out',
      target: runnerTarget,
      state: 'active',
      updatedAt: Date.now(),
    });

    render(<TerminalModal open target={{ kind: 'runner', runnerId, conversationId, cwd }} />);

    if (shared) {
      expect(screen.getByText('Terminal is open in the pop-out')).toBeInTheDocument();
      expect(createTerminalWebSocketMock).not.toHaveBeenCalled();
    } else {
      expect(screen.queryByText('Terminal is open in the pop-out')).not.toBeInTheDocument();
      await waitFor(() => expect(createTerminalWebSocketMock).toHaveBeenCalledOnce());
    }
  });

  it('opens and tracks separate conversation windows in the same runner directory', async () => {
    const firstTarget = { ...runner, cwd: '/runner/first' };
    const secondTarget = { ...firstTarget, conversationId: 'conv-b' };
    const firstWindow = popOutWindow(
      'http://localhost:3000/terminal?runnerId=runner-1&conversationId=conv-a&cwd=%2Frunner%2Ffirst'
    );
    const secondWindow = popOutWindow(
      'http://localhost:3000/terminal?runnerId=runner-1&conversationId=conv-b&cwd=%2Frunner%2Ffirst'
    );
    const openSpy = vi
      .spyOn(window, 'open')
      .mockReturnValueOnce(firstWindow as unknown as Window)
      .mockReturnValueOnce(secondWindow as unknown as Window);
    const { rerender } = await openTerminal({ target: firstTarget });
    fireEvent.click(screen.getByRole('button', { name: 'Open terminal in new window' }));
    expect(firstWindow.focus).toHaveBeenCalledOnce();

    rerender(<TerminalModal open target={secondTarget} />);
    await waitFor(() => expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(2));
    fireEvent.click(screen.getByRole('button', { name: 'Open terminal in new window' }));
    expect(secondWindow.focus).toHaveBeenCalledOnce();
    expect(openSpy.mock.calls[0][1]).toBe(getTerminalPopOutWindowName(firstTarget));
    expect(openSpy.mock.calls[1][1]).toBe(getTerminalPopOutWindowName(secondTarget));
    expect(openSpy.mock.calls[0][1]).not.toBe(openSpy.mock.calls[1][1]);

    rerender(<TerminalModal open target={firstTarget} />);
    fireEvent.click(screen.getByRole('button', { name: 'Focus pop-out' }));
    expect(firstWindow.focus).toHaveBeenCalledTimes(2);
    expect(secondWindow.focus).toHaveBeenCalledOnce();
    expect(openSpy).toHaveBeenCalledTimes(2);
    expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(2);
  });

  it('reconnects a remote terminal without changing its runner target', async () => {
    const onStopped = vi.fn();
    const { socket: firstSocket } = await openTerminal({ target: runner, onStopped });
    firstSocket.message({ type: 'replay-complete' });
    const interrupt = screen.getByRole('button', { name: /^Ctrl\+C/ });
    expect(interrupt).toBeEnabled();
    firstSocket.emit(new Event('close'));

    expect(interrupt).toBeDisabled();
    fireEvent.click(interrupt);
    expect(screen.getByRole('status')).toHaveTextContent(/^Connecting$/);
    await waitFor(() => expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(2), {
      timeout: 1500,
    });
    expect(createTerminalWebSocketMock).toHaveBeenLastCalledWith({
      target: runner,
      rows: 23,
      cols: 80,
    });
    expect(interrupt).toBeDisabled();
    const secondSocket = sockets[1];
    secondSocket.message({ type: 'replay-complete' });
    expect(interrupt).toBeEnabled();
    fireEvent.click(interrupt);
    expect(secondSocket.send).toHaveBeenCalledWith(JSON.stringify({ type: 'input', data: '\x03' }));
    expect(firstSocket.send).not.toHaveBeenCalledWith(
      JSON.stringify({ type: 'input', data: '\x03' })
    );

    vi.useFakeTimers();
    secondSocket.emit(new CloseEvent('close', { code: 1008, reason: 'Workspace session ended' }));
    expect(onStopped).toHaveBeenCalledExactlyOnceWith('Workspace session ended');
    expect(screen.getByText('Workspace session ended')).toBeInTheDocument();
    expect(interrupt).toBeDisabled();
    await act(async () => vi.advanceTimersByTimeAsync(2000));
    expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(2);
  });

  it('allows ghostty-web to process terminal keystrokes', async () => {
    const { terminal, socket } = await openTerminal();
    socket.message({ type: 'replay-complete' });
    expect(terminal.handleKey(new KeyboardEvent('keydown', { key: 'a' }))).toBe(false);
    expect(terminal.handleKey(new KeyboardEvent('keydown', { key: 'Tab' }))).toBe(false);
  });

  it('does not dismiss the terminal when Escape is pressed outside its input', async () => {
    const { socket } = await openTerminal();
    for (const target of [screen.getByRole('button', { name: 'More keys' }), document.body]) {
      fireEvent.keyDown(target, { key: 'Escape', code: 'Escape' });
    }

    expect(socket.close).not.toHaveBeenCalled();
  });

  it('sends Escape keydowns from the Ghostty host and textarea to the socket', async () => {
    const { Ghostty, InputHandler } =
      await vi.importActual<typeof import('ghostty-web')>('ghostty-web');
    const ghostty = await Ghostty.load();
    const { terminal, socket } = await openTerminal();
    const host = screen.getByTestId('terminal-host');
    const textarea = document.createElement('textarea');
    host.append(textarea);
    // Exercise Ghostty's actual DOM key handling, rather than injecting an encoded escape byte.
    const inputHandler = new InputHandler(
      ghostty,
      host,
      (data) => terminal.emitData(data),
      vi.fn(),
      undefined,
      (event) => terminal.handleKey(event) ?? false
    );
    socket.message({ type: 'replay-complete' });

    try {
      for (const target of [host, textarea]) {
        target.focus();
        expect(target).toHaveFocus();
        socket.send.mockClear();
        expect(fireEvent.keyDown(target, { key: 'Escape', code: 'Escape' })).toBe(false);
        expect(socket.send).toHaveBeenCalledExactlyOnceWith(
          JSON.stringify({ type: 'input', data: '\x1b' })
        );
        expect(socket.close).not.toHaveBeenCalled();
        expect(target).toHaveFocus();
      }
    } finally {
      inputHandler.dispose();
    }
  });

  describe('touch scrolling', () => {
    const point = (y: number, x = 25, identifier = 1) => ({
      identifier,
      clientX: x,
      clientY: y,
    });
    const setupTouchTerminal = async (ready = true) => {
      const { socket, terminal, rerender } = await openTerminal();
      terminal.wasmTerm.isAlternateScreen.mockReturnValue(false);
      if (ready) socket.message({ type: 'replay-complete' });
      const host = screen.getByTestId('terminal-host');
      const canvas = document.createElement('canvas');
      host.append(canvas);
      // Reproduce Ghostty's unconditional canvas touchend focus listener.
      canvas.addEventListener('touchend', () => terminal.focus());
      terminal.focus.mockClear();
      socket.send.mockClear();
      return { rerender, terminal, socket, host, canvas };
    };

    it('scrolls history in both directions and accumulates small movements into rows', async () => {
      const { terminal, socket, canvas } = await setupTouchTerminal();
      fireEvent.touchStart(canvas, { touches: [point(100)] });
      expect(fireEvent.touchMove(canvas, { touches: [point(160)] })).toBe(false);
      expect(terminal.scrollLines).toHaveBeenLastCalledWith(-3);
      fireEvent.touchMove(canvas, { touches: [point(164)] });
      fireEvent.touchMove(canvas, { touches: [point(172)] });
      expect(terminal.scrollLines).toHaveBeenCalledTimes(1);
      fireEvent.touchMove(canvas, { touches: [point(180)] });
      expect(terminal.scrollLines).toHaveBeenLastCalledWith(-1);
      fireEvent.touchMove(canvas, { touches: [point(140)] });
      expect(terminal.scrollLines).toHaveBeenLastCalledWith(2);
      fireEvent.touchEnd(canvas, { touches: [] });
      expect(terminal.focus).not.toHaveBeenCalled();
      expect(socket.send).not.toHaveBeenCalled();
    });

    it('keeps tap-to-type and ignores small finger jitter', async () => {
      const { terminal, canvas } = await setupTouchTerminal();
      expect(fireEvent.touchStart(canvas, { touches: [point(100)] })).toBe(true);
      expect(fireEvent.touchMove(canvas, { touches: [point(104)] })).toBe(true);
      fireEvent.touchEnd(canvas, { touches: [] });
      expect(terminal.scrollLines).not.toHaveBeenCalled();
      expect(terminal.focus).toHaveBeenCalledOnce();
    });

    it('does not turn horizontal swipes or canceled gestures into scrolling or taps', async () => {
      const { terminal, canvas } = await setupTouchTerminal();
      fireEvent.touchStart(canvas, { touches: [point(100)] });
      expect(fireEvent.touchMove(canvas, { touches: [point(105, 100)] })).toBe(true);
      fireEvent.touchMove(canvas, { touches: [point(200, 100)] });
      fireEvent.touchEnd(canvas, { touches: [] });
      expect(terminal.scrollLines).not.toHaveBeenCalled();
      expect(terminal.focus).not.toHaveBeenCalled();

      fireEvent.touchStart(canvas, { touches: [point(100)] });
      fireEvent.touchCancel(canvas, { touches: [] });
      fireEvent.touchMove(canvas, { touches: [point(200)] });
      expect(terminal.scrollLines).not.toHaveBeenCalled();
    });

    it('leaves pinch gestures to the browser without resuming a swipe on the remaining finger', async () => {
      const { terminal, canvas } = await setupTouchTerminal();
      fireEvent.touchStart(canvas, { touches: [point(100)] });
      const touches = [point(120), point(80, 80, 2)];
      expect(fireEvent.touchStart(canvas, { touches })).toBe(true);
      expect(fireEvent.touchMove(canvas, { touches })).toBe(true);
      expect(fireEvent.touchEnd(canvas, { touches: [point(120)] })).toBe(true);
      expect(fireEvent.touchMove(canvas, { touches: [point(200)] })).toBe(true);
      expect(fireEvent.touchEnd(canvas, { touches: [] })).toBe(true);
      expect(terminal.scrollLines).not.toHaveBeenCalled();
      expect(terminal.focus).not.toHaveBeenCalled();
      fireEvent.touchStart(canvas, { touches: [point(100)] });
      fireEvent.touchEnd(canvas, { touches: [] });
      expect(terminal.focus).toHaveBeenCalledOnce();
    });

    it('routes swipes to mouse-tracking apps without duplicate input or local scrolling', async () => {
      const { terminal, socket, canvas } = await setupTouchTerminal();
      terminal.wasmTerm.isAlternateScreen.mockReturnValue(true);
      fireEvent.touchStart(canvas, { touches: [point(85)] });
      fireEvent.touchMove(canvas, { touches: [point(45)] });
      expect(socket.send).toHaveBeenCalledExactlyOnceWith(
        JSON.stringify({ type: 'input', data: '\x1b[<65;3;3M'.repeat(2) })
      );
      fireEvent.touchMove(canvas, { touches: [point(85)] });
      expect(socket.send).toHaveBeenLastCalledWith(
        JSON.stringify({ type: 'input', data: '\x1b[<64;3;5M'.repeat(2) })
      );
      expect(terminal.scrollLines).not.toHaveBeenCalled();
    });

    it.each([
      false,
      true,
    ])('uses mode-aware cursor keys for apps without mouse tracking (application mode: %s)', async (applicationMode) => {
      const { terminal, socket, canvas } = await setupTouchTerminal();
      terminal.wasmTerm.isAlternateScreen.mockReturnValue(true);
      terminal.wasmTerm.hasMouseTracking.mockReturnValue(false);
      terminal.getMode.mockReturnValue(applicationMode);
      fireEvent.touchStart(canvas, { touches: [point(85)] });
      fireEvent.touchMove(canvas, { touches: [point(45)] });
      expect(socket.send).toHaveBeenCalledExactlyOnceWith(
        JSON.stringify({ type: 'input', data: `\x1b${applicationMode ? 'O' : '['}B`.repeat(2) })
      );
      fireEvent.touchMove(canvas, { touches: [point(85)] });
      expect(socket.send).toHaveBeenLastCalledWith(
        JSON.stringify({ type: 'input', data: `\x1b${applicationMode ? 'O' : '['}A`.repeat(2) })
      );
      expect(terminal.scrollLines).not.toHaveBeenCalled();
    });

    it('does not scroll or send application input during replay', async () => {
      const { terminal, socket, canvas } = await setupTouchTerminal(false);
      for (const alternateScreen of [false, true]) {
        terminal.wasmTerm.isAlternateScreen.mockReturnValue(alternateScreen);
        fireEvent.touchStart(canvas, { touches: [point(100)] });
        fireEvent.touchMove(canvas, { touches: [point(160)] });
        fireEvent.touchEnd(canvas, { touches: [] });
      }
      expect(terminal.scrollLines).not.toHaveBeenCalled();
      expect(socket.send).not.toHaveBeenCalled();
    });

    it.each([
      'close',
      'exit',
    ])('allows reading history after %s without sending input to a stopped app', async (event) => {
      const { terminal, socket, canvas } = await setupTouchTerminal();
      if (event === 'exit') {
        socket.message({ type: 'exit', code: 0 });
      } else {
        socket.readyState = WebSocket.CLOSED;
        socket.emit(new Event('close'));
      }
      fireEvent.touchStart(canvas, { touches: [point(100)] });
      fireEvent.touchMove(canvas, { touches: [point(160)] });
      expect(terminal.scrollLines).toHaveBeenCalledExactlyOnceWith(-3);
      terminal.wasmTerm.isAlternateScreen.mockReturnValue(true);
      fireEvent.touchMove(canvas, { touches: [point(220)] });
      expect(socket.send).not.toHaveBeenCalled();
    });

    it('keeps native key-row gestures separate and removes listeners when closed', async () => {
      const { terminal, host, canvas, rerender } = await setupTouchTerminal();
      const strip = screen.getByRole('group', { name: 'Terminal keys' });
      fireEvent.touchStart(strip, { touches: [point(100)] });
      expect(fireEvent.touchMove(strip, { touches: [point(160)] })).toBe(true);
      expect(terminal.scrollLines).not.toHaveBeenCalled();

      fireEvent.touchStart(canvas, { touches: [point(100)] });
      const removeListener = vi.spyOn(host, 'removeEventListener');
      rerender(<TerminalModal open={false} target={localTarget} />);
      for (const event of ['touchstart', 'touchmove', 'touchend', 'touchcancel']) {
        expect(removeListener).toHaveBeenCalledWith(event, expect.any(Function), true);
      }
      fireEvent.touchMove(canvas, { touches: [point(160)] });
      expect(terminal.scrollLines).not.toHaveBeenCalled();
    });
  });

  it('reports wheel events to mouse-tracking apps and leaves normal scrollback to Ghostty', async () => {
    const { socket, terminal } = await openTerminal();
    socket.message({ type: 'replay-complete' });
    const event = new WheelEvent('wheel', { clientX: 25, clientY: 45, deltaY: 10 });
    expect(terminal.handleWheel(event)).toBe(true);
    expect(socket.send).toHaveBeenCalledWith(
      JSON.stringify({ type: 'input', data: '\x1b[<65;3;3M' })
    );

    terminal.wasmTerm.isAlternateScreen.mockReturnValue(false);
    socket.send.mockClear();
    expect(terminal.handleWheel(new WheelEvent('wheel', { deltaY: 10 }))).toBe(false);
    expect(socket.send).not.toHaveBeenCalled();
  });

  it('detaches views when switching tabs and reattaches to the same shell identity', async () => {
    await openTerminal();
    fireEvent.click(screen.getByRole('button', { name: 'New terminal tab' }));
    await waitFor(() => expect(sockets).toHaveLength(2));
    expect(sockets[0].close).toHaveBeenCalledOnce();
    const secondId = createTerminalWebSocketMock.mock.calls[1][0].terminalId;
    expect(secondId).toBeTruthy();

    fireEvent.keyDown(screen.getAllByRole('tab')[1], { key: 'ArrowLeft' });
    await waitFor(() => expect(sockets).toHaveLength(3));
    expect(createTerminalWebSocketMock.mock.calls[2][0]).not.toHaveProperty('terminalId');
    await waitFor(() => expect(screen.getAllByRole('tab')[0]).toHaveFocus());
    expect(MockTerminal.instances[2].focus).not.toHaveBeenCalled();

    fireEvent.click(screen.getAllByRole('tab')[1]);
    await waitFor(() => expect(sockets).toHaveLength(4));
    expect(createTerminalWebSocketMock.mock.calls[3][0].terminalId).toBe(secondId);
    expect(sockets[1].close).toHaveBeenCalledOnce();
    expect(sockets[2].close).toHaveBeenCalledOnce();
  });

  it('follows live directories and foreground programs even without OSC output', async () => {
    const onReady = vi.fn();
    const { socket, terminal } = await openTerminal({ onReady });
    const ready = { ...readyEvent(localTarget.cwd), sessionId: 'session-1' };
    socket.message(ready);
    socket.message({ type: 'replay-complete' });
    socket.message({ type: 'status', cwd: '/home/user', homeDir: '/home/user' });
    expect(screen.getByRole('tab', { name: '~' })).toBeInTheDocument();
    socket.message({
      type: 'status',
      cwd: '/home/user/workspace/kodelet',
      homeDir: '/home/user',
    });
    expect(screen.getByRole('tab', { name: '~/workspace/kodelet' })).toBeInTheDocument();
    socket.message({ type: 'status', cwd: '/tmp/project/frontend' });
    expect(screen.getByRole('tab', { name: '/tmp/project/frontend' })).toBeInTheDocument();
    socket.message({ type: 'status', cwd: '/tmp/project/frontend', foregroundCommand: 'btop' });
    expect(screen.getByRole('tab', { name: 'btop' })).toBeInTheDocument();
    socket.message({ type: 'status', cwd: '/tmp/project/frontend', foregroundCommand: '' });
    expect(screen.getByRole('tab', { name: '/tmp/project/frontend' })).toBeInTheDocument();

    // Malformed metadata must neither rename a tab nor be written as terminal output.
    const writes = terminal.write.mock.calls.length;
    socket.message({ type: 'status', cwd: 12, foregroundCommand: 'bad' });
    socket.message({ type: 'status', cwd: 'relative/path' });
    socket.message({ type: 'status', cwd: '/tmp', foregroundCommand: {} });
    socket.message({ type: 'status', cwd: '/tmp', homeDir: {} });
    expect(screen.getByRole('tab', { name: '/tmp/project/frontend' })).toBeInTheDocument();
    expect(terminal.write).toHaveBeenCalledTimes(writes);
    expect(onReady).toHaveBeenCalledExactlyOnceWith(ready);
    expect(createTerminalWebSocketMock).toHaveBeenCalledOnce();

    fireEvent.click(screen.getByRole('button', { name: 'Rename terminal tab' }));
    const input = screen.getByRole('textbox', { name: 'Terminal tab name' });
    fireEvent.change(input, { target: { value: 'Monitor' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    socket.message({ type: 'status', cwd: '/tmp/project/backend', foregroundCommand: 'btop' });
    expect(screen.getByRole('tab', { name: 'Monitor' })).toBeInTheDocument();

    // Live CWD changes must not change the identity used to close this shell.
    fireEvent.click(screen.getByRole('button', { name: 'Close Monitor' }));
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    await waitFor(() =>
      expect(closeTerminalMock).toHaveBeenCalledExactlyOnceWith(localTarget, '', 'session-1')
    );
  });

  it('does not let shell prompt titles mask foreground programs before or after status updates', async () => {
    const { socket } = await openTerminal();
    const status = (foregroundCommand = '') =>
      socket.message({
        type: 'status',
        cwd: '/home/user/workspace/kodelet',
        homeDir: '/home/user',
        foregroundCommand,
      });
    const prompt = '\x1b]0;user@runner:~/workspace/kodelet\x07';
    socket.output(prompt);
    status();
    expect(screen.getByRole('tab', { name: '~/workspace/kodelet' })).toBeInTheDocument();

    // btop need not emit an OSC title: the process status must win over the prompt.
    status('btop');
    expect(screen.getByRole('tab', { name: 'btop' })).toBeInTheDocument();
    socket.output(prompt); // A late/replayed prompt must not mask a known foreground job either.
    expect(screen.getByRole('tab', { name: 'btop' })).toBeInTheDocument();
    status();
    expect(screen.getByRole('tab', { name: '~/workspace/kodelet' })).toBeInTheDocument();
  });

  it('follows shell directories and program OSC titles without overriding custom tab names', async () => {
    const { socket } = await openTerminal();
    expect(screen.getByRole('tab', { name: '/tmp/project' })).toBeInTheDocument();
    // Fedora's Bash prompt reports cd through OSC 0, not OSC 7.
    socket.output('\x1b]0;user@runner:~/workspace/kodelet\x07');
    expect(screen.getByRole('tab', { name: '~/workspace/kodelet' })).toBeInTheDocument();
    socket.message({ type: 'status', cwd: '/workspace/kodelet', homeDir: '/workspace' });
    socket.output('\x1b]7;file://runner/workspace/frontend\x07');
    expect(screen.getByRole('tab', { name: '~/frontend' })).toBeInTheDocument();
    socket.output('\x1b]7;file://runner/workspace/backend\x07\x1b]2;nvim main.go\x1b\\');
    expect(screen.getByRole('tab', { name: 'nvim main.go' })).toBeInTheDocument();
    socket.message({ type: 'status', cwd: '/workspace/backend', foregroundCommand: 'nvim foo.go' });
    expect(screen.getByRole('tab', { name: 'nvim main.go' })).toBeInTheDocument();
    // Clearing an explicit title restores the latest process fallback.
    socket.output('\x1b]2;\x07');
    expect(screen.getByRole('tab', { name: 'nvim foo.go' })).toBeInTheDocument();
    socket.message({ type: 'status', cwd: '/workspace/backend' });
    expect(screen.getByRole('tab', { name: '/workspace/backend' })).toBeInTheDocument();
    // When a program exits, the shell's next prompt title replaces its title.
    socket.output('\x1b]2;Leaving nvim\x07\x1b]0;user@runner:/workspace/backend\x07');
    expect(screen.getByRole('tab', { name: '/workspace/backend' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Rename terminal tab' }));
    const input = screen.getByRole('textbox', { name: 'Terminal tab name' });
    fireEvent.change(input, { target: { value: 'Editor' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    socket.output('\x1b]7;file://runner/workspace/backend\x07');
    socket.output('\x1b]2;pytest\x07');
    expect(screen.getByRole('tab', { name: 'Editor' })).toBeInTheDocument();
    expect(createTerminalWebSocketMock).toHaveBeenCalledOnce();
  });

  it('shows terminal open failures and waits for explicit reconnect without stopping the workspace', async () => {
    const onStopped = vi.fn();
    const { socket } = await openTerminal({ onStopped });
    vi.useFakeTimers();
    socket.message({ type: 'info', text: 'Runner terminal session limit reached (8).' });
    socket.emit(new CloseEvent('close', { code: 1013, reason: 'Failed to open runner terminal' }));
    await act(async () => vi.advanceTimersByTimeAsync(2000));
    expect(createTerminalWebSocketMock).toHaveBeenCalledOnce();
    expect(screen.getByText('Runner terminal session limit reached (8).')).toBeInTheDocument();
    expect(onStopped).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'New terminal tab' })).toBeEnabled();
    vi.useRealTimers();
    fireEvent.click(screen.getByRole('button', { name: 'Reconnect' }));
    await waitFor(() => expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(2));
  });

  it('keeps the embedded terminal live when opening the current cwd is blocked', async () => {
    const openSpy = vi.spyOn(window, 'open').mockReturnValue(null);
    const { socket } = await openTerminal();
    fireEvent.click(screen.getByRole('button', { name: 'Open terminal in new window' }));
    expect(openSpy).toHaveBeenCalledExactlyOnceWith(
      localPopOutURL,
      getTerminalPopOutWindowName(localTarget),
      popOutFeatures
    );
    expect(socket.close).not.toHaveBeenCalled();
    expect(screen.queryByText('Terminal is open in the pop-out')).not.toBeInTheDocument();
  });

  it.each([
    'closes',
    'navigates away',
  ])('resumes the embedded terminal when the pop-out %s', async (action) => {
    const popup = popOutWindow(localPopOutURL);
    const openSpy = vi.spyOn(window, 'open').mockReturnValue(popup as unknown as Window);
    const { socket } = await openTerminal();
    fireEvent.click(screen.getByRole('button', { name: 'Open terminal in new window' }));
    act(() => window.dispatchEvent(new Event('focus')));
    await waitFor(() => expect(socket.close).toHaveBeenCalledOnce());
    expect(popup.focus).toHaveBeenCalledOnce();
    expect(screen.getByTestId('terminal-host')).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByText('Terminal is open in the pop-out')).toBeInTheDocument();
    expect(createTerminalWebSocketMock).toHaveBeenCalledOnce();

    fireEvent.click(screen.getByRole('button', { name: 'Focus pop-out' }));
    expect(openSpy).toHaveBeenCalledOnce();
    expect(popup.focus).toHaveBeenCalledTimes(2);

    if (action === 'closes') {
      popup.closed = true;
    } else {
      popup.location.href = 'https://example.com/';
      writeTerminalPopOutRecord({
        id: 'navigated-pop-out',
        target: localTarget,
        state: 'closing',
        updatedAt: Date.now() - TERMINAL_POP_OUT_RELOAD_GRACE_PERIOD - 1,
      });
    }
    act(() => window.dispatchEvent(new Event('focus')));
    await waitFor(() => expect(createTerminalWebSocketMock).toHaveBeenCalledTimes(2));
    expect(screen.getByTestId('terminal-host')).not.toHaveAttribute('aria-disabled');
    expect(screen.queryByText('Terminal is open in the pop-out')).not.toBeInTheDocument();

    // Stale events from the detached socket must not affect the restored view.
    socket.message({ type: 'exit', code: 7 });
    socket.emit(new Event('close'));
    socket.emit(new Event('error'));
    expect(MockTerminal.instances[1].writeln).not.toHaveBeenCalled();
    expect(screen.queryByText('Disconnected')).not.toBeInTheDocument();
    expect(screen.queryByText('Terminal connection failed')).not.toBeInTheDocument();
  });

  it.each([
    { name: 'opener reloads', lease: {}, age: 0 },
    { name: 'mobile pop-out is frozen', lease: { state: 'active' as const }, age: 60_000 },
  ])('keeps the embedded terminal paused when the $name', ({ lease, age }) => {
    const record: TerminalPopOutRecord = {
      id: 'existing-pop-out',
      target: localTarget,
      updatedAt: Date.now() - age,
      ...lease,
    };
    writeTerminalPopOutRecord(record);
    expect(JSON.parse(window.localStorage.getItem(TERMINAL_POP_OUT_STORAGE_KEY) || 'null')).toEqual(
      {
        records: [record],
        version: 3,
      }
    );
    render(<TerminalModal open target={localTarget} />);
    expect(screen.getByTestId('terminal-host')).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByText('Terminal is open in the pop-out')).toBeInTheDocument();
    expect(createTerminalWebSocketMock).not.toHaveBeenCalled();
    expect(readTerminalPopOutRecordForTarget(localTarget)).toEqual(record);
  });

  it('removes an abandoned closing record after the reload grace period', async () => {
    const record: TerminalPopOutRecord = {
      id: 'closed-pop-out',
      target: localTarget,
      state: 'closing',
      updatedAt: Date.now() - TERMINAL_POP_OUT_RELOAD_GRACE_PERIOD - 1,
    };
    writeTerminalPopOutRecord(record);
    await openTerminal();
    expect(screen.getByTestId('terminal-host')).not.toHaveAttribute('aria-disabled');
    expect(readTerminalPopOutRecordForTarget(localTarget)).toBeNull();
  });

  it.each([
    {
      name: 'local directories',
      first: localTarget,
      second: { ...localTarget, cwd: '/tmp/other' },
    },
    {
      name: 'runner conversations',
      first: runnerTarget,
      second: { ...runnerTarget, conversationId: 'conv-b' },
    },
    {
      name: 'local and remote terminals at the same cwd',
      first: { ...localTarget, cwd: runnerTarget.cwd },
      second: runnerTarget,
    },
  ])('keeps separate pop-out leases for $name', ({ first, second }) => {
    const firstRecord = { id: 'first-pop-out', target: first, updatedAt: Date.now() };
    const secondRecord = { id: 'second-pop-out', target: second, updatedAt: Date.now() + 1 };
    writeTerminalPopOutRecord(firstRecord);
    writeTerminalPopOutRecord(secondRecord);
    expect(readTerminalPopOutRecordForTarget(first)).toEqual(firstRecord);
    expect(readTerminalPopOutRecordForTarget(second)).toEqual(secondRecord);

    clearTerminalPopOutRecord(firstRecord.id);
    expect(readTerminalPopOutRecordForTarget(first)).toBeNull();
    expect(readTerminalPopOutRecordForTarget(second)).toEqual(secondRecord);
  });

  it.each([
    { name: 'local', target: localTarget, href: localPopOutURL },
    { name: 'missing', target: localTarget, href: 'about:blank' },
    {
      name: 'conversation-scoped',
      target: runnerTarget,
      href: 'http://localhost:3000/terminal?runnerId=runner-1&conversationId=conv-a&cwd=%2Frunner%2Fproject',
    },
  ])('focuses a persisted $name pop-out, reopening blank windows at the target URL', ({
    target,
    href,
  }) => {
    const popup = popOutWindow(href);
    const openSpy = vi.spyOn(window, 'open').mockReturnValue(popup as unknown as Window);
    writeTerminalPopOutRecord({
      id: 'other-tab-pop-out',
      target,
      state: 'active',
      updatedAt: Date.now(),
    });
    render(<TerminalModal open target={target} />);
    expect(screen.getByText('Terminal is open in the pop-out')).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Open terminal in new window' })
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Focus pop-out' }));
    expect(openSpy).toHaveBeenCalledExactlyOnceWith(
      '',
      getTerminalPopOutWindowName(target),
      popOutFeatures
    );
    expect(popup.location.href).toBe(href === 'about:blank' ? localPopOutURL : href);
    expect(popup.focus).toHaveBeenCalledOnce();
    expect(createTerminalWebSocketMock).not.toHaveBeenCalled();
  });
});

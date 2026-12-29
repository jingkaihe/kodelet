import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import apiService from '../../services/api';
import type { BrowserSession, BrowserTarget } from '../../types';
import BrowserPanel from './BrowserPanel';

type Command = { id: number; method: string; params: Record<string, unknown> };

class BrowserSocket extends EventTarget {
  readyState = 0;
  commands: Command[] = [];
  responses = new Map<string, Record<string, unknown>>();
  errors = new Map<string, string>();
  close = vi.fn(() => {
    this.readyState = 3;
  });
  send = (data: string) => {
    const request: Command = JSON.parse(data);
    this.commands.push(request);
    const result =
      this.responses.get(request.method) ||
      (request.method === 'Page.getFrameTree'
        ? { frameTree: { frame: { id: 'main-frame', url: 'http://localhost:1234' } } }
        : {});
    const error = this.errors.get(request.method);
    queueMicrotask(() => {
      if (this.readyState === 1)
        this.dispatchEvent(
          new MessageEvent('message', {
            data: JSON.stringify({
              id: request.id,
              ...(error ? { error: { message: error } } : { result }),
            }),
          })
        );
    });
  };
  event(method: string, params: Record<string, unknown>) {
    this.dispatchEvent(new MessageEvent('message', { data: JSON.stringify({ method, params }) }));
  }
  params(method: string) {
    return this.commands
      .filter((request) => request.method === method)
      .map((request) => request.params);
  }
}

const target: BrowserTarget = { runnerId: 'runner-1', conversationId: 'conv-1' };
const session: BrowserSession = {
  id: 'handle-1',
  sessionId: 'chrome-1',
  cwd: '/workspace',
  devTools: false,
};
let sockets: BrowserSocket[];
let disconnectObserver: ReturnType<typeof vi.fn>;
let resizeViewport: () => void;

const connect = async (socket = sockets[0]) => {
  await act(async () => {
    socket.readyState = 1;
    socket.dispatchEvent(new Event('open'));
  });
  await waitFor(() => expect(screen.getByLabelText('Remote browser input')).toBeEnabled());
  return socket;
};

const open = async () => {
  const result = render(<BrowserPanel target={target} />);
  await waitFor(() => expect(sockets).toHaveLength(1));
  const socket = await connect();
  return { ...result, socket, input: screen.getByLabelText('Remote browser input') };
};

const showFrame = async (
  socket: BrowserSocket,
  sessionId = 1,
  data = 'YQ==',
  metadata = { deviceWidth: 800, deviceHeight: 600 }
) => {
  await act(async () => socket.event('Page.screencastFrame', { sessionId, data, metadata }));
  return screen.getByRole('img', { name: 'Runner browser page' });
};

const openFrame = async (deviceWidth = 800, deviceHeight = 600) => {
  const view = await open();
  fireEvent.load(await showFrame(view.socket, 1, 'YQ==', { deviceWidth, deviceHeight }));
  return view;
};

const touch = { pointerType: 'touch', pointerId: 7, clientX: 110, clientY: 245 };
const button = (name: string) => screen.getByRole('button', { name });

beforeEach(() => {
  sockets = [];
  disconnectObserver = vi.fn();
  vi.stubGlobal(
    'PointerEvent',
    class extends MouseEvent {
      pointerId: number;
      pointerType: string;

      constructor(type: string, init: PointerEventInit = {}) {
        super(type, init);
        this.pointerId = init.pointerId ?? 1;
        this.pointerType = init.pointerType ?? 'mouse';
      }
    }
  );
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: () => void) {
        resizeViewport = callback;
      }
      observe = vi.fn();
      disconnect = disconnectObserver;
    }
  );
  // jsdom has no pressed pointers, so capturing one always throws.
  vi.spyOn(HTMLElement.prototype, 'setPointerCapture').mockReturnValue(undefined);
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(400);
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(300);
  vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(true);
  vi.spyOn(HTMLImageElement.prototype, 'naturalWidth', 'get').mockReturnValue(800);
  vi.spyOn(HTMLImageElement.prototype, 'naturalHeight', 'get').mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    x: 10,
    y: 20,
    left: 10,
    top: 20,
    right: 410,
    bottom: 320,
    width: 400,
    height: 300,
    toJSON: () => ({}),
  });
  vi.spyOn(apiService, 'openBrowserSession').mockResolvedValue(session);
  vi.spyOn(apiService, 'createBrowserWebSocket').mockImplementation(() => {
    const socket = new BrowserSocket();
    sockets.push(socket);
    return socket as unknown as WebSocket;
  });
  vi.spyOn(apiService, 'stopBrowserSession').mockResolvedValue(undefined);
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('BrowserPanel', () => {
  it('ignores address submissions while connecting and enables Stop when connected', async () => {
    const user = userEvent.setup();
    render(<BrowserPanel target={target} />);
    const connecting = button('Connecting browser');
    expect(connecting).toBeDisabled();
    expect(connecting).toHaveAttribute('aria-busy', 'true');
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    await waitFor(() => expect(sockets).toHaveLength(1));
    await user.type(screen.getByLabelText('Browser address'), '{Enter}');
    const socket = await connect();
    expect(socket.params('Page.navigate')).toHaveLength(0);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();

    fireEvent.load(await showFrame(socket));
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(screen.getByLabelText('Remote browser input')).not.toHaveAttribute('aria-describedby');
    const stop = button('Stop conversation browser');
    expect(stop).toBeEnabled();
    expect(stop).toHaveClass('workspace-browser-session-button', 'is-stop');
    expect(stop).not.toHaveAttribute('aria-busy');
  });

  it('opens the target with debugging and an uncapped 2x CSS-pixel viewport', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(2300);
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(1800);
    const { socket } = await open();
    expect(apiService.openBrowserSession).toHaveBeenCalledWith(target, expect.any(AbortSignal));
    expect(apiService.createBrowserWebSocket).toHaveBeenCalledWith('handle-1');
    expect(socket.commands.map((entry) => entry.method)).toEqual(
      expect.arrayContaining([
        'Page.enable',
        'Runtime.enable',
        'Network.enable',
        'Page.startScreencast',
      ])
    );
    expect(screen.getByLabelText('Browser address')).toHaveValue('http://localhost:1234');
    await waitFor(() =>
      expect(socket.params('Emulation.setDeviceMetricsOverride')).toEqual([
        { width: 2300, height: 1800, deviceScaleFactor: 2, mobile: false },
      ])
    );
    expect(socket.params('Page.startScreencast')[0]).toEqual({
      format: 'jpeg',
      quality: 95,
    });
  });

  it('acknowledges rendered frames and bounds the waiting frame queue', async () => {
    const { socket } = await open();
    const image = await showFrame(socket);
    const acknowledged = () =>
      socket.params('Page.screencastFrameAck').map((item) => item.sessionId);
    expect(acknowledged()).toEqual([]);
    await showFrame(socket, 2, 'Yg==');
    await showFrame(socket, 3, 'Yw==');
    expect(acknowledged()).toEqual([2]);
    fireEvent.load(image);
    expect(acknowledged()).toEqual([2, 1]);
    const latest = screen.getByRole('img', { name: 'Runner browser page' });
    expect(latest).toHaveAttribute('src', 'data:image/jpeg;base64,Yw==');
    fireEvent.load(latest);
    expect(acknowledged()).toEqual([2, 1, 3]);
  });

  it('debounces panel resizing and ignores hidden viewport measurements', async () => {
    const width = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get');
    const height = vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get');
    const { socket, unmount } = await open();
    await waitFor(() =>
      expect(socket.params('Emulation.setDeviceMetricsOverride')).toHaveLength(1)
    );
    width.mockReturnValue(500);
    resizeViewport();
    width.mockReturnValue(700);
    height.mockReturnValue(1500);
    resizeViewport();
    await waitFor(() =>
      expect(socket.params('Emulation.setDeviceMetricsOverride')).toHaveLength(2)
    );
    expect(socket.params('Emulation.setDeviceMetricsOverride')[1]).toMatchObject({
      width: 700,
      height: 1500,
    });
    vi.useFakeTimers();
    width.mockReturnValue(0);
    resizeViewport();
    await act(async () => vi.advanceTimersByTime(100));
    expect(socket.params('Emulation.setDeviceMetricsOverride')).toHaveLength(2);
    width.mockReturnValue(800);
    resizeViewport();
    unmount();
    await act(async () => vi.advanceTimersByTime(100));
    expect(socket.params('Emulation.setDeviceMetricsOverride')).toHaveLength(2);
  });

  it('resynchronizes the capture surface after main-frame navigation even at the same size', async () => {
    const { socket } = await open();
    await waitFor(() =>
      expect(socket.params('Emulation.setDeviceMetricsOverride')).toHaveLength(1)
    );
    vi.useFakeTimers();
    await act(async () => {
      socket.event('Page.frameNavigated', {
        frame: { id: 'child', parentId: 'main-frame', url: 'http://localhost:1234/frame' },
      });
      vi.advanceTimersByTime(100);
    });
    expect(socket.params('Emulation.setDeviceMetricsOverride')).toHaveLength(1);
    await act(async () => {
      socket.event('Page.frameNavigated', {
        frame: { id: 'main-frame', url: 'http://localhost:1234/next' },
      });
      vi.advanceTimersByTime(100);
    });
    expect(socket.params('Emulation.setDeviceMetricsOverride')).toHaveLength(2);
    await act(async () => {
      socket.event('Page.loadEventFired', {});
      vi.advanceTimersByTime(100);
    });
    expect(socket.params('Emulation.setDeviceMetricsOverride')).toEqual(
      Array(3).fill({ width: 400, height: 300, deviceScaleFactor: 2, mobile: false })
    );
  });

  it.each([
    1, 1.5, 2, 3,
  ])('maps a 2x capture to CSS coordinates on a %sx display', async (devicePixelRatio) => {
    vi.stubGlobal('devicePixelRatio', devicePixelRatio);
    // The encoded image is 800x600, but metadata and input stay at 400x300.
    const { socket, input } = await openFrame(400, 300);
    const pointer = { clientX: 110, clientY: 95, button: 0 };
    fireEvent.pointerDown(input, pointer);
    fireEvent.pointerUp(input, pointer);
    fireEvent.wheel(input, { ...pointer, deltaY: 10 });
    expect(socket.params('Input.dispatchMouseEvent')).toEqual([
      expect.objectContaining({ type: 'mousePressed', x: 100, y: 75 }),
      expect.objectContaining({ type: 'mouseReleased', x: 100, y: 75 }),
      expect.objectContaining({ type: 'mouseWheel', x: 100, y: 75, deltaY: 10 }),
    ]);
    fireEvent.pointerDown(input, { ...pointer, pointerType: 'touch' });
    fireEvent.pointerUp(input, { ...pointer, pointerType: 'touch' });
    expect(socket.params('Input.dispatchTouchEvent')[0]).toMatchObject({
      type: 'touchStart',
      touchPoints: [{ x: 100, y: 75, id: 1 }],
    });
    fireEvent.click(screen.getByRole('tab', { name: 'Inspect' }));
    fireEvent.click(button('Pick element'));
    await act(async () => {
      fireEvent.pointerDown(input, pointer);
      fireEvent.pointerUp(input, pointer);
    });
    expect(socket.params('Runtime.evaluate')[0].expression).toContain(
      'document.elementFromPoint(100, 75)'
    );
  });

  it.each([
    {
      width: 800,
      height: 400,
      clientX: 110,
      clientY: 120,
      x: 200,
      y: 100,
      marginX: 110,
      marginY: 30,
    },
    {
      width: 400,
      height: 800,
      clientX: 172.5,
      clientY: 95,
      x: 100,
      y: 200,
      marginX: 20,
      marginY: 95,
    },
  ])('maps a contained $width × $height frame and ignores its margins', async ({
    width,
    height,
    clientX,
    clientY,
    x,
    y,
    marginX,
    marginY,
  }) => {
    vi.spyOn(HTMLImageElement.prototype, 'naturalWidth', 'get').mockReturnValue(width / 2);
    vi.spyOn(HTMLImageElement.prototype, 'naturalHeight', 'get').mockReturnValue(height / 2);
    const { socket, input } = await openFrame(width, height);
    fireEvent.pointerDown(input, { clientX: marginX, clientY: marginY, button: 0, buttons: 1 });
    fireEvent.pointerUp(input, { clientX: marginX, clientY: marginY, button: 0 });
    fireEvent.wheel(input, { clientX: marginX, clientY: marginY, deltaY: 10 });
    expect(socket.params('Input.dispatchMouseEvent')).toHaveLength(0);
    fireEvent.pointerDown(input, { clientX, clientY, button: 0, buttons: 1 });
    fireEvent.pointerUp(input, { clientX, clientY, button: 0 });
    expect(socket.params('Input.dispatchMouseEvent')).toEqual([
      expect.objectContaining({ type: 'mousePressed', x, y }),
      expect.objectContaining({ type: 'mouseReleased', x, y }),
    ]);
  });

  it('releases a captured pointer dragged outside the displayed frame', async () => {
    const { socket, input } = await openFrame();
    Object.defineProperty(input, 'hasPointerCapture', { value: () => true });
    fireEvent.pointerUp(input, { clientX: 1000, clientY: 1000, button: 0 });
    expect(socket.params('Input.dispatchMouseEvent')[0]).toMatchObject({
      type: 'mouseReleased',
      x: 799,
      y: 599,
    });
  });

  it('waits for a decoded frame, then scales mouse and wheel input without scrolling the portal', async () => {
    const { socket, input } = await open();
    const decoded = vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(false);
    const image = await showFrame(socket);
    fireEvent.pointerDown(input, { clientX: 110, clientY: 95, button: 0, buttons: 1 });
    expect(socket.params('Input.dispatchMouseEvent')).toHaveLength(0);
    decoded.mockReturnValue(true);
    fireEvent.load(image);
    fireEvent.pointerDown(input, { clientX: 110, clientY: 95, button: 0, buttons: 1 });
    fireEvent.pointerUp(input, { clientX: 110, clientY: 95, button: 0, buttons: 0 });
    const wheel = new WheelEvent('wheel', {
      clientX: 110,
      clientY: 95,
      deltaY: 2,
      deltaMode: 1,
      bubbles: true,
      cancelable: true,
    });
    await act(async () => input.dispatchEvent(wheel));
    expect(wheel.defaultPrevented).toBe(true);
    const mouse = socket.params('Input.dispatchMouseEvent');
    expect(mouse).toEqual([
      expect.objectContaining({ type: 'mousePressed', x: 200, y: 150, button: 'left', buttons: 1 }),
      expect.objectContaining({
        type: 'mouseReleased',
        x: 200,
        y: 150,
        button: 'left',
        buttons: 0,
      }),
      expect.objectContaining({ type: 'mouseWheel', x: 200, y: 150, deltaY: 32 }),
    ]);
  });

  it('forwards scaled touch swipes and taps as native gestures, not mouse drags', async () => {
    const { socket, input } = await openFrame();
    const capture = vi.fn();
    Object.defineProperty(input, 'setPointerCapture', { value: capture });

    expect(fireEvent.pointerDown(input, touch)).toBe(false);
    expect(input).not.toHaveFocus();
    expect(capture).toHaveBeenCalledWith(7);
    fireEvent.pointerMove(input, { ...touch, clientX: 160, clientY: 145 });
    fireEvent.pointerMove(input, { ...touch, clientX: -20, clientY: -20 });
    expect(input).not.toHaveFocus();
    // Releasing outside the frame must still finish the captured gesture.
    fireEvent.pointerUp(input, { ...touch, clientX: -20, clientY: -20 });
    expect(input).not.toHaveFocus();
    fireEvent.pointerDown(input, touch);
    fireEvent.pointerUp(input, touch);
    expect(input).toHaveFocus();

    expect(socket.params('Input.dispatchTouchEvent')).toEqual([
      { type: 'touchStart', touchPoints: [{ id: 7, x: 200, y: 450 }], modifiers: 0 },
      { type: 'touchMove', touchPoints: [{ id: 7, x: 300, y: 250 }], modifiers: 0 },
      { type: 'touchMove', touchPoints: [{ id: 7, x: 0, y: 0 }], modifiers: 0 },
      { type: 'touchEnd', touchPoints: [], modifiers: 0 },
      { type: 'touchStart', touchPoints: [{ id: 7, x: 200, y: 450 }], modifiers: 0 },
      { type: 'touchEnd', touchPoints: [], modifiers: 0 },
    ]);
    expect(socket.params('Input.dispatchMouseEvent')).toHaveLength(0);
  });

  it.each([
    'pointerCancel',
    'lostPointerCapture',
    'blur',
    'unmount',
  ] as const)('cancels an active touch on %s without turning it into a tap', async (finish) => {
    const { socket, input, unmount } = await openFrame();
    fireEvent.pointerDown(input, touch);
    if (finish === 'unmount') unmount();
    else fireEvent[finish](input, touch);
    expect(input).not.toHaveFocus();

    expect(socket.params('Input.dispatchTouchEvent').map((event) => event.type)).toEqual([
      'touchStart',
      'touchCancel',
    ]);
    expect(socket.params('Input.dispatchTouchEvent')[1].touchPoints).toEqual([]);
    if (finish !== 'unmount') {
      fireEvent.pointerMove(input, touch);
      fireEvent.pointerUp(input, touch);
      expect(socket.params('Input.dispatchTouchEvent')).toHaveLength(2);
      fireEvent.pointerDown(input, { ...touch, pointerId: 8 });
      fireEvent.pointerUp(input, { ...touch, pointerId: 8 });
      expect(socket.params('Input.dispatchTouchEvent').map((event) => event.type)).toEqual([
        'touchStart',
        'touchCancel',
        'touchStart',
        'touchEnd',
      ]);
    }
    expect(socket.params('Input.dispatchMouseEvent')).toHaveLength(0);
  });

  it('ignores additional fingers without interrupting the active touch', async () => {
    const { socket, input } = await openFrame();
    fireEvent.pointerDown(input, touch);
    const second = { ...touch, pointerId: 8 };
    fireEvent.pointerDown(input, second);
    fireEvent.pointerMove(input, second);
    fireEvent.pointerCancel(input, second);
    fireEvent.lostPointerCapture(input, second);
    fireEvent.pointerUp(input, second);
    fireEvent.pointerMove(input, { ...touch, clientY: 145 });
    fireEvent.pointerUp(input, touch);
    fireEvent.lostPointerCapture(input, touch);

    expect(socket.params('Input.dispatchTouchEvent').map((event) => event.type)).toEqual([
      'touchStart',
      'touchMove',
      'touchEnd',
    ]);
    expect(socket.params('Input.dispatchMouseEvent')).toHaveLength(0);
  });

  it('does not focus the keyboard after a swipe returns to its starting point', async () => {
    const { input } = await openFrame();
    fireEvent.pointerDown(input, touch);
    fireEvent.pointerMove(input, { ...touch, clientY: 145 });
    fireEvent.pointerUp(input, touch);
    expect(input).not.toHaveFocus();

    fireEvent.pointerDown(input, touch);
    fireEvent.pointerMove(input, { ...touch, clientX: 112, clientY: 247 });
    fireEvent.pointerUp(input, { ...touch, clientX: 112, clientY: 247 });
    expect(input).toHaveFocus();
  });

  it('does not start touches on undecoded frames or letterbox margins', async () => {
    const { socket, input } = await open();
    const decoded = vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(false);
    vi.spyOn(HTMLImageElement.prototype, 'naturalHeight', 'get').mockReturnValue(400);
    const image = await showFrame(socket, 1, 'YQ==', { deviceWidth: 800, deviceHeight: 400 });
    const tap = { ...touch, clientY: 120 };
    fireEvent.pointerDown(input, tap);
    decoded.mockReturnValue(true);
    fireEvent.load(image);
    fireEvent.pointerUp(input, tap);
    fireEvent.pointerDown(input, { ...tap, clientY: 30 });
    fireEvent.pointerMove(input, tap);
    fireEvent.pointerUp(input, tap);
    expect(socket.params('Input.dispatchTouchEvent')).toHaveLength(0);
    expect(socket.params('Input.dispatchMouseEvent')).toHaveLength(0);
    fireEvent.pointerDown(input, tap);
    fireEvent.pointerUp(input, tap);
    expect(socket.params('Input.dispatchTouchEvent')).toHaveLength(2);
  });

  it('confines keyboard forwarding to the viewport without intercepting F6', async () => {
    const { socket, input } = await open();
    const address = screen.getByLabelText('Browser address');
    fireEvent.keyDown(address, { key: 'x', code: 'KeyX' });
    expect(socket.params('Input.dispatchKeyEvent')).toHaveLength(0);
    input.focus();
    fireEvent.keyDown(input, { key: 'a', code: 'KeyA', keyCode: 65 });
    fireEvent.keyUp(input, { key: 'a', code: 'KeyA', keyCode: 65 });
    expect(socket.params('Input.dispatchKeyEvent')).toEqual([
      expect.objectContaining({ type: 'keyDown', key: 'a', text: 'a', windowsVirtualKeyCode: 65 }),
      expect.objectContaining({ type: 'keyUp', key: 'a' }),
    ]);
    fireEvent.keyDown(input, { key: 'F6', code: 'F6' });
    fireEvent.keyUp(input, { key: 'F6', code: 'F6' });
    expect(input).toHaveFocus();
    expect(socket.params('Input.dispatchKeyEvent').slice(2)).toEqual([
      expect.objectContaining({ type: 'rawKeyDown', key: 'F6', code: 'F6' }),
      expect.objectContaining({ type: 'keyUp', key: 'F6', code: 'F6' }),
    ]);
  });

  it('forwards IME composition and pasted text once', async () => {
    const { socket, input } = await open();
    fireEvent.compositionStart(input);
    fireEvent.keyDown(input, { key: 'Process', isComposing: true });
    fireEvent.input(input, { target: { value: '文' }, inputType: 'insertCompositionText' });
    expect(socket.params('Input.insertText')).toHaveLength(0);
    fireEvent.compositionEnd(input, { data: '文字' });
    fireEvent.input(input, { target: { value: '文字' }, inputType: 'insertFromComposition' });
    fireEvent.paste(input, { clipboardData: { getData: () => 'pasted text' } });
    expect(socket.params('Input.insertText').map((item) => item.text)).toEqual([
      '文字',
      'pasted text',
    ]);
  });

  it('navigates with Enter, displays navigation errors, and supports history/reload without a Go button', async () => {
    const user = userEvent.setup();
    const { socket } = await open();
    const address = screen.getByLabelText('Browser address');
    expect(screen.queryByRole('button', { name: 'Go' })).not.toBeInTheDocument();
    socket.responses.set('Page.navigate', { errorText: 'net::ERR_CONNECTION_REFUSED' });
    fireEvent.change(address, {
      target: { value: 'localhost:4567/abc' },
    });
    await user.type(address, '{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent('net::ERR_CONNECTION_REFUSED');
    expect(socket.params('Page.navigate')[0]).toEqual({
      url: 'http://localhost:4567/abc',
    });
    socket.responses.set('Page.getNavigationHistory', {
      currentIndex: 1,
      entries: [{ id: 10 }, { id: 20 }, { id: 30 }],
    });
    fireEvent.click(button('Back'));
    await waitFor(() =>
      expect(socket.params('Page.navigateToHistoryEntry')[0]).toEqual({ entryId: 10 })
    );
    fireEvent.click(button('Forward'));
    await waitFor(() =>
      expect(socket.params('Page.navigateToHistoryEntry')[1]).toEqual({ entryId: 30 })
    );
    fireEvent.click(button('Reload page'));
    expect(socket.params('Page.reload')).toHaveLength(1);
    fireEvent.change(address, {
      target: { value: 'javascript:alert(1)' },
    });
    await user.type(address, '{Enter}');
    expect(screen.getByRole('alert')).toHaveTextContent('Use an HTTP or HTTPS address');
    expect(socket.params('Page.navigate')).toHaveLength(1);
  });

  it.each([
    'alert',
    'confirm',
    'beforeunload',
  ])('shows a shared %s dialog safely without stealing focus or answering automatically', async (type) => {
    const { socket } = await open();
    const address = screen.getByLabelText('Browser address');
    address.focus();
    const message = '<img src=x onerror=alert(1)> Continue?';
    await act(async () => socket.event('Page.javascriptDialogOpening', { type, message }));
    const dialog = screen.getByRole('dialog', { name: 'Page JavaScript dialog' });
    expect(dialog).toHaveAccessibleDescription(message);
    expect(within(dialog).queryByRole('img')).not.toBeInTheDocument();
    expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument();
    expect(address).toHaveFocus();
    expect(socket.params('Page.handleJavaScriptDialog')).toHaveLength(0);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Accept' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(socket.params('Page.handleJavaScriptDialog')[0]).toEqual({ accept: true });
  });

  it.each([true, false])('handles a prompt explicitly with accept=%s', async (accept) => {
    const { socket } = await open();
    await act(async () =>
      socket.event('Page.javascriptDialogOpening', {
        type: 'prompt',
        message: 'Name?',
        defaultPrompt: 'Default name',
      })
    );
    const input = screen.getByLabelText('Dialog prompt text');
    expect(input).toHaveValue('Default name');
    fireEvent.keyDown(input, { key: 'a', code: 'KeyA' });
    fireEvent.change(input, { target: { value: 'New name' } });
    expect(socket.params('Input.dispatchKeyEvent')).toHaveLength(0);
    expect(socket.params('Input.insertText')).toHaveLength(0);
    fireEvent.click(button(accept ? 'Accept' : 'Dismiss'));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(socket.params('Page.handleJavaScriptDialog')[0]).toEqual(
      accept ? { accept: true, promptText: 'New name' } : { accept: false }
    );
  });

  it('honors shared dialog closure and does not clear a newer dialog on a late reply', async () => {
    const { socket } = await open();
    await act(async () =>
      socket.event('Page.javascriptDialogOpening', { type: 'confirm', message: 'First dialog' })
    );
    vi.spyOn(socket, 'send').mockImplementationOnce((data) => {
      socket.commands.push(JSON.parse(data));
    });
    fireEvent.click(button('Dismiss'));
    expect(button('Accept')).toBeDisabled();
    expect(button('Dismiss')).toBeDisabled();
    const [request] = socket.commands.filter(
      ({ method }) => method === 'Page.handleJavaScriptDialog'
    );
    await act(async () => {
      socket.event('Page.javascriptDialogClosed', { result: false });
      socket.event('Page.javascriptDialogOpening', { type: 'alert', message: 'Next dialog' });
      socket.dispatchEvent(
        new MessageEvent('message', {
          data: JSON.stringify({ id: request.id, result: {} }),
        })
      );
    });
    expect(screen.getByRole('dialog')).toHaveTextContent('Next dialog');
    expect(button('Accept')).toBeEnabled();
    await act(async () => socket.event('Page.javascriptDialogClosed', { result: true }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(socket.params('Page.handleJavaScriptDialog')).toHaveLength(1);
  });

  it('shows dialog command errors and allows retry without silently dismissing', async () => {
    const { socket } = await open();
    await act(async () =>
      socket.event('Page.javascriptDialogOpening', { type: 'confirm', message: 'Continue?' })
    );
    socket.errors.set('Page.handleJavaScriptDialog', 'Could not handle dialog');
    fireEvent.click(button('Dismiss'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not handle dialog');
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(button('Dismiss')).toBeEnabled();
    socket.errors.clear();
    fireEvent.click(button('Dismiss'));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('collapses developer tools and lets the selected tab reopen them', async () => {
    await open();
    const tab = screen.getByRole('tab', { name: 'Inspect' });
    fireEvent.click(tab);
    fireEvent.click(button('Pick element'));
    fireEvent.click(button('Collapse developer tools'));
    expect(screen.queryByRole('tabpanel')).not.toBeInTheDocument();
    expect(tab).toHaveAttribute('aria-selected', 'false');
    expect(tab).toHaveFocus();
    fireEvent.click(tab);
    expect(screen.getByRole('tabpanel')).toBeInTheDocument();
    expect(button('Pick element')).toHaveAttribute('aria-pressed', 'false');
  });

  it('renders console text safely and evaluates in the remote page', async () => {
    const { socket } = await open();
    fireEvent.click(screen.getByRole('tab', { name: 'Console' }));
    const html = '<img src=x onerror=alert(1)>';
    await act(async () =>
      socket.event('Runtime.consoleAPICalled', { type: 'log', args: [{ value: html }] })
    );
    expect(screen.getByRole('log')).toHaveTextContent(html);
    expect(within(screen.getByRole('log')).queryByRole('img')).not.toBeInTheDocument();
    socket.responses.set('Runtime.evaluate', { result: { value: 42 } });
    fireEvent.change(screen.getByLabelText('Console expression'), { target: { value: '21 * 2' } });
    fireEvent.click(button('Run'));
    await waitFor(() => expect(screen.getByRole('log')).toHaveTextContent('42'));
    expect(socket.params('Runtime.evaluate')[0]).toMatchObject({
      expression: '21 * 2',
      timeout: 10000,
    });
    await waitFor(() => expect(socket.params('Runtime.releaseObjectGroup')).toHaveLength(1));
    fireEvent.click(button('Clear console'));
    expect(screen.getByRole('log')).toBeEmptyDOMElement();
  });

  it('surfaces browser-side evaluation termination without disconnecting', async () => {
    const { socket } = await open();
    socket.errors.set('Runtime.evaluate', 'Execution was terminated');
    fireEvent.click(screen.getByRole('tab', { name: 'Console' }));
    fireEvent.change(screen.getByLabelText('Console expression'), {
      target: { value: 'while (true) {}' },
    });
    fireEvent.click(button('Run'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Execution was terminated');
    expect(socket.params('Runtime.evaluate')[0].timeout).toBe(10000);
    expect(socket.close).not.toHaveBeenCalled();
    expect(button('Run')).toBeEnabled();
  });

  it('updates the address for main-frame SPA navigation, not child frames', async () => {
    const { socket } = await open();
    await act(async () =>
      socket.event('Page.navigatedWithinDocument', {
        frameId: 'child-frame',
        url: 'http://localhost:1234/iframe',
      })
    );
    expect(screen.getByLabelText('Browser address')).toHaveValue('http://localhost:1234');
    await act(async () =>
      socket.event('Page.navigatedWithinDocument', {
        frameId: 'main-frame',
        url: 'http://localhost:1234/settings',
      })
    );
    expect(screen.getByLabelText('Browser address')).toHaveValue('http://localhost:1234/settings');
  });

  it('surfaces admission errors without opening a socket', async () => {
    vi.mocked(apiService.openBrowserSession).mockRejectedValue(
      new Error('Browser access is disabled on the control plane.')
    );
    render(<BrowserPanel target={target} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('Browser access is disabled');
    expect(apiService.createBrowserWebSocket).not.toHaveBeenCalled();
    expect(button('Reconnect browser')).toBeEnabled();
  });

  it('keeps the connection available when stopping is rejected', async () => {
    const { socket } = await open();
    vi.mocked(apiService.stopBrowserSession).mockRejectedValue(new Error('Permission denied'));
    fireEvent.click(button('Stop conversation browser'));
    expect(button('Stopping browser')).toBeDisabled();
    expect(button('Stopping browser')).toHaveAttribute('aria-busy', 'true');
    expect(await screen.findByRole('alert')).toHaveTextContent('Permission denied');
    expect(socket.close).not.toHaveBeenCalled();
    expect(screen.getByLabelText('Remote browser input')).toBeEnabled();
    expect(button('Stop conversation browser')).toBeEnabled();
  });

  it('keeps stop styling while a pending stop loses its connection', async () => {
    const { socket } = await open();
    let resolveStop: () => void = () => {};
    vi.mocked(apiService.stopBrowserSession).mockReturnValue(
      new Promise<void>((resolve) => {
        resolveStop = resolve;
      })
    );
    fireEvent.click(button('Stop conversation browser'));
    await act(async () => socket.dispatchEvent(new Event('close')));
    const stoppingButton = button('Stopping browser');
    expect(stoppingButton).toBeDisabled();
    expect(stoppingButton).toHaveClass('is-stop');
    expect(stoppingButton).not.toHaveClass('is-start');
    await act(async () => resolveStop());
    expect(button('Start browser')).toHaveClass('is-start');
  });

  it('bounds network entries and displays responses and failures', async () => {
    const { socket } = await open();
    fireEvent.click(screen.getByRole('tab', { name: 'Network' }));
    await act(async () => {
      for (let i = 0; i < 205; i++)
        socket.event('Network.requestWillBeSent', {
          requestId: String(i),
          request: { method: 'GET', url: `http://localhost:1234/${i}` },
        });
      socket.event('Network.responseReceived', { requestId: '203', response: { status: 404 } });
      socket.event('Network.loadingFailed', { requestId: '204', errorText: 'net::ERR_FAILED' });
    });
    expect(screen.getAllByRole('row')).toHaveLength(201);
    expect(screen.queryByText('http://localhost:1234/0')).not.toBeInTheDocument();
    expect(screen.getByText('404')).toBeInTheDocument();
    expect(screen.getByText('net::ERR_FAILED')).toBeInTheDocument();
  });

  it.each([
    'mouse',
    'touch',
  ])('picks a read-only element snapshot with %s without activating the remote application', async (pointerType) => {
    const { socket, input } = await openFrame();
    socket.responses.set('Runtime.evaluate', {
      result: { value: { html: '<button>Save</button>' } },
    });
    fireEvent.click(screen.getByRole('tab', { name: 'Inspect' }));
    fireEvent.click(button('Pick element'));
    fireEvent.pointerDown(input, { clientX: 110, clientY: 95, button: 0, pointerType });
    fireEvent.pointerUp(input, { clientX: 110, clientY: 95, button: 0, pointerType });
    await screen.findByText(/<button>Save<\/button>/);
    expect(socket.params('Input.dispatchMouseEvent')).toHaveLength(0);
    expect(socket.params('Input.dispatchTouchEvent')).toHaveLength(0);
    expect(socket.params('Runtime.evaluate')[0].expression).toContain(
      'document.elementFromPoint(200, 150)'
    );
    expect(socket.params('Runtime.evaluate')[0].timeout).toBe(10000);
  });

  it('explains missing DevTools assets instead of loading third-party scripts', async () => {
    await open();
    fireEvent.click(screen.getByRole('tab', { name: 'DevTools' }));
    expect(
      screen.getByText(/requires compiled DevTools assets configured on the runner/)
    ).toBeInTheDocument();
    expect(screen.queryByTitle('Runner Chrome DevTools')).not.toBeInTheDocument();
  });

  it('embeds only the authenticated session DevTools endpoint when available', async () => {
    vi.mocked(apiService.openBrowserSession).mockResolvedValue({ ...session, devTools: true });
    await open();
    fireEvent.click(screen.getByRole('tab', { name: 'DevTools' }));
    expect(screen.getByTitle('Runner Chrome DevTools')).toHaveAttribute(
      'src',
      apiService.browserDevToolsURL(session.id)
    );
  });

  const showAgentDialog = async (socket: BrowserSocket) => {
    await act(async () =>
      socket.event('Page.javascriptDialogOpening', { type: 'alert', message: 'Agent dialog' })
    );
    expect(screen.getByRole('dialog')).toHaveTextContent('Agent dialog');
  };

  it('detaches without stopping the shared session and ignores late connection resolution', async () => {
    const { socket, unmount } = await open();
    await showAgentDialog(socket);
    unmount();
    expect(socket.close).toHaveBeenCalledTimes(1);
    expect(socket.params('Page.handleJavaScriptDialog')).toHaveLength(0);
    expect(disconnectObserver).toHaveBeenCalled();
    expect(apiService.stopBrowserSession).not.toHaveBeenCalled();

    let resolve: (value: BrowserSession) => void = () => {};
    vi.mocked(apiService.openBrowserSession).mockReturnValue(
      new Promise((done) => {
        resolve = done;
      })
    );
    const pending = render(<BrowserPanel target={target} />);
    pending.unmount();
    await act(async () => resolve(session));
    expect(sockets).toHaveLength(1);
    const calls = vi.mocked(apiService.openBrowserSession).mock.calls;
    const signal = calls[calls.length - 1]?.[1];
    expect(signal?.aborted).toBe(true);
  });

  it('reconnects explicitly after a dropped socket and stops only on request', async () => {
    const { socket } = await open();
    await showAgentDialog(socket);
    await act(async () => socket.dispatchEvent(new Event('close')));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(socket.params('Page.handleJavaScriptDialog')).toHaveLength(0);
    expect(screen.getByLabelText('Remote browser input')).toBeDisabled();
    expect(screen.getByRole('alert')).toHaveTextContent('Browser disconnected');
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(sockets).toHaveLength(1);
    const reconnect = button('Reconnect browser');
    expect(reconnect).toHaveClass('workspace-browser-session-button', 'is-start');
    expect(reconnect.querySelector('.lucide-play')).toBeInTheDocument();
    fireEvent.click(reconnect);
    await waitFor(() => expect(sockets).toHaveLength(2));
    await connect(sockets[1]);
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(apiService.openBrowserSession).toHaveBeenCalledTimes(2);
    await showAgentDialog(sockets[1]);
    fireEvent.click(button('Stop conversation browser'));
    const startButton = await screen.findByRole('button', { name: 'Start browser' });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(apiService.stopBrowserSession).toHaveBeenCalledWith('handle-1');
    expect(sockets[1].close).toHaveBeenCalledTimes(1);
    expect(startButton).toHaveClass('workspace-browser-session-button', 'is-start');
    expect(startButton.querySelector('.lucide-play')).toBeInTheDocument();
    expect(startButton.textContent).toBe('');
    expect(screen.getByRole('form', { name: 'Browser navigation' })).toContainElement(startButton);
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(screen.queryByText('Browser stopped')).not.toBeInTheDocument();
    expect(screen.queryByText('Start browser')).not.toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    fireEvent.click(startButton);
    expect(button('Connecting browser')).toBeDisabled();
    await waitFor(() => expect(sockets).toHaveLength(3));
    await connect(sockets[2]);
    expect(apiService.openBrowserSession).toHaveBeenCalledTimes(3);
    expect(button('Stop conversation browser')).toBeEnabled();
  });
});

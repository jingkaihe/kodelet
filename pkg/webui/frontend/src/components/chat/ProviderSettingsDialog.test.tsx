import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import apiService from '../../services/api';
import ProviderSettingsDialog from './ProviderSettingsDialog';

vi.mock('../../services/api', () => ({
  default: {
    getCodexProviderStatus: vi.fn(),
    startCodexDeviceLogin: vi.fn(),
    getCodexDeviceLogin: vi.fn(),
    cancelCodexDeviceLogin: vi.fn(),
    getCopilotProviderStatus: vi.fn(),
    startCopilotDeviceLogin: vi.fn(),
    getCopilotDeviceLogin: vi.fn(),
    cancelCopilotDeviceLogin: vi.fn(),
    getAnthropicProviderStatus: vi.fn(),
    startAnthropicOAuthLogin: vi.fn(),
    completeAnthropicOAuthLogin: vi.fn(),
    cancelAnthropicOAuthLogin: vi.fn(),
  },
}));

const api = vi.mocked(apiService);
const devices = [
  {
    name: 'ChatGPT',
    pending: {
      id: 'codex-login',
      status: 'pending',
      verificationUrl: 'https://auth.openai.com/codex/device',
      userCode: 'ABCD-EFGH',
    },
    start: api.startCodexDeviceLogin,
    poll: api.getCodexDeviceLogin,
    cancel: api.cancelCodexDeviceLogin,
  },
  {
    name: 'GitHub Copilot',
    pending: {
      id: 'copilot-login',
      status: 'pending',
      verificationUrl: 'https://github.com/login/device',
      userCode: 'USER-123',
    },
    start: api.startCopilotDeviceLogin,
    poll: api.getCopilotDeviceLogin,
    cancel: api.cancelCopilotDeviceLogin,
  },
] as const;

const anthropic = {
  name: 'Anthropic',
  pending: {
    id: 'anthropic-login',
    status: 'pending',
    authorizationUrl: 'https://claude.ai/oauth/authorize?test=1',
  },
  cancel: api.cancelAnthropicOAuthLogin,
} as const;

const providers = [...devices, anthropic];

const openDialog = async () => {
  const onClose = vi.fn();
  await act(async () => {
    render(<ProviderSettingsDialog onClose={onClose} />);
  });
  return onClose;
};

const startLogin = async (name: string) => {
  const onClose = await openDialog();
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: `Connect ${name}` }));
  });
  return onClose;
};

const advancePoll = () => act(() => vi.advanceTimersByTimeAsync(1200));

describe('ProviderSettingsDialog', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.resetAllMocks();
    api.getCodexProviderStatus.mockResolvedValue({ provider: 'codex', connected: false });
    api.getCopilotProviderStatus.mockResolvedValue({ provider: 'copilot', connected: false });
    api.getAnthropicProviderStatus.mockResolvedValue({ provider: 'anthropic', connected: false });
    for (const { start, pending } of devices) start.mockResolvedValue(pending);
    api.startAnthropicOAuthLogin.mockResolvedValue(anthropic.pending);
    for (const { cancel } of providers) cancel.mockResolvedValue(undefined);
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it('offers a connection action for each subscription provider', async () => {
    await openDialog();
    expect(screen.getByRole('dialog', { name: 'Provider settings' })).toBeVisible();
    for (const { name } of providers) {
      const card = within(screen.getByRole('article', { name }));
      expect(card.getByText('Not connected')).toBeVisible();
      expect(card.getByRole('button', { name: `Connect ${name}` })).toBeEnabled();
    }
  });

  it.each(devices)('shows the $name code and polls once per interval until connected', async ({
    name,
    pending,
    poll,
    cancel,
  }) => {
    poll
      .mockResolvedValueOnce({ ...pending })
      .mockResolvedValueOnce({ id: pending.id, status: 'connected' });
    await startLogin(name);

    expect(screen.getByRole('heading', { name: `Connect ${name}` })).toBeVisible();
    expect(screen.getByLabelText(`${name} device code`)).toHaveTextContent(pending.userCode);
    const link = pending.verificationUrl.replace('https://', '');
    expect(screen.getByRole('link', { name: link })).toHaveAttribute(
      'href',
      pending.verificationUrl
    );
    expect(screen.getByRole('button', { name: 'Copy device code' })).toBeEnabled();

    await advancePoll();
    expect(poll).toHaveBeenCalledExactlyOnceWith(pending.id);
    expect(screen.getByText('Waiting for sign-in…')).toBeVisible();
    await advancePoll();
    expect(poll).toHaveBeenCalledTimes(2);
    const card = within(screen.getByRole('article', { name }));
    expect(card.getByText('Connected')).toBeVisible();
    expect(card.getByRole('button', { name: `Reconnect ${name}` })).toBeEnabled();
    await advancePoll();
    expect(poll).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByRole('button', { name: 'Close provider settings' }));
    expect(cancel).not.toHaveBeenCalled();
  });

  it('includes the authorization code field in the focus trap while Connect is disabled', async () => {
    vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([
      new DOMRect(0, 0, 100, 44),
    ] as unknown as DOMRectList);
    await startLogin('Anthropic');
    const close = screen.getByRole('button', { name: 'Close provider settings' });
    const input = screen.getByRole('textbox', { name: 'Anthropic authorization code' });
    expect(screen.getByRole('button', { name: 'Complete Anthropic sign-in' })).toBeDisabled();

    const link = screen.getByRole('link');
    link.focus();
    expect(fireEvent.keyDown(link, { key: 'Tab' })).toBe(true);
    close.focus();
    fireEvent.keyDown(close, { key: 'Tab', shiftKey: true });
    expect(input).toHaveFocus();
    fireEvent.keyDown(input, { key: 'Tab' });
    expect(close).toHaveFocus();
  });

  it('opens the Anthropic authorization link and connects with the returned code', async () => {
    const { id, authorizationUrl } = anthropic.pending;
    api.completeAnthropicOAuthLogin.mockResolvedValue({ id, status: 'connected' });
    await startLogin('Anthropic');
    expect(screen.getByRole('link', { name: 'claude.ai/oauth/authorize' })).toHaveAttribute(
      'href',
      authorizationUrl
    );
    const code = 'authorization-code#state';
    fireEvent.change(screen.getByLabelText('Anthropic authorization code'), {
      target: { value: code },
    });
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Complete Anthropic sign-in' }));
    });
    expect(api.completeAnthropicOAuthLogin).toHaveBeenCalledWith(id, code);
    const card = within(screen.getByRole('article', { name: 'Anthropic' }));
    expect(card.getByText('Connected')).toBeVisible();
    expect(card.getByRole('button', { name: 'Reconnect Anthropic' })).toBeEnabled();
  });

  it.each(providers)('cancels a pending $name login on close', async ({
    name,
    cancel,
    pending,
  }) => {
    const onClose = await startLogin(name);
    fireEvent.click(screen.getByRole('button', { name: 'Close provider settings' }));
    expect(cancel).toHaveBeenCalledExactlyOnceWith(pending.id);
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('retries a rate-limited login and cancels only the active provider on Escape', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const pending = { id: 'pending-copilot', status: 'pending' } as const;
    api.startCopilotDeviceLogin.mockResolvedValueOnce(pending);
    api.getCopilotDeviceLogin
      .mockRejectedValueOnce(Object.assign(new Error('Retry later'), { status: 429 }))
      .mockResolvedValueOnce({ ...pending, userCode: 'UPDATED' });
    const onClose = await startLogin('GitHub Copilot');
    await advancePoll();
    expect(screen.getByText(/temporarily unavailable/)).toBeVisible();
    await advancePoll();
    expect(screen.getByLabelText('GitHub Copilot device code')).toHaveTextContent('UPDATED');
    expect(screen.getByText('Waiting for sign-in…')).toBeVisible();

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(api.cancelCopilotDeviceLogin).toHaveBeenCalledWith(pending.id);
    expect(api.cancelCodexDeviceLogin).not.toHaveBeenCalled();
    expect(api.cancelAnthropicOAuthLogin).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('stops polling when the server reports a terminal session error', async () => {
    api.getCodexDeviceLogin.mockRejectedValue(
      Object.assign(new Error('Codex device login not found'), { status: 404 })
    );
    await startLogin('ChatGPT');
    await advancePoll();
    expect(screen.getByRole('alert')).toHaveTextContent('Codex device login not found');
    expect(screen.getByRole('button', { name: 'Try again' })).toBeEnabled();
    await advancePoll();
    expect(api.getCodexDeviceLogin).toHaveBeenCalledOnce();
  });
});

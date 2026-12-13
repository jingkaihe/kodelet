import { Check, CircleAlert, ExternalLink, X } from 'lucide-react';
import React from 'react';
import { trapTabFocus } from '../../features/chat/useDialogFocus';
import apiService from '../../services/api';
import type { AnthropicOAuthLogin, DeviceLogin } from '../../types';
import { cn } from '../../utils';
import Spinner from '../Spinner';
import { CopyButton } from '../tool-renderers/shared';

const DEVICE_LOGIN_POLL_INTERVAL = 1200;

const formatProviderURL = (value?: string): string => {
  if (!value) {
    return 'Sign-in page';
  }
  try {
    const url = new URL(value);
    return `${url.host}${url.pathname === '/' ? '' : url.pathname}`;
  } catch {
    return value;
  }
};

const OpenAIIcon: React.FC<{ className?: string }> = ({ className }) => (
  <svg aria-hidden="true" className={className} fill="currentColor" viewBox="0 0 24 24">
    <path d="M22.2819 9.8211a5.9847 5.9847 0 0 0-.5157-4.9108 6.0462 6.0462 0 0 0-6.5098-2.9A6.0651 6.0651 0 0 0 4.9807 4.1818a5.9847 5.9847 0 0 0-3.9977 2.9 6.0462 6.0462 0 0 0 .7427 7.0966 5.98 5.98 0 0 0 .511 4.9107 6.051 6.051 0 0 0 6.5146 2.9001A5.9847 5.9847 0 0 0 13.2599 24a6.0557 6.0557 0 0 0 5.7718-4.2058 5.9894 5.9894 0 0 0 3.9977-2.9001 6.0557 6.0557 0 0 0-.7475-7.0729zm-9.022 12.6081a4.4755 4.4755 0 0 1-2.8764-1.0408l.1419-.0804 4.7783-2.7582a.7948.7948 0 0 0 .3927-.6813v-6.7369l2.02 1.1686a.071.071 0 0 1 .038.052v5.5826a4.504 4.504 0 0 1-4.4945 4.4944zm-9.6607-4.1254a4.4708 4.4708 0 0 1-.5346-3.0137l.142.0852 4.783 2.7582a.7712.7712 0 0 0 .7806 0l5.8428-3.3685v2.3324a.0804.0804 0 0 1-.0332.0615L9.74 19.9502a4.4992 4.4992 0 0 1-6.1408-1.6464zM2.3408 7.8956a4.485 4.485 0 0 1 2.3655-1.9728V11.6a.7664.7664 0 0 0 .3879.6765l5.8144 3.3543-2.0201 1.1685a.0757.0757 0 0 1-.071 0l-4.8303-2.7865A4.504 4.504 0 0 1 2.3408 7.872zm16.5963 3.8558L13.1038 8.364 15.1192 7.2a.0757.0757 0 0 1 .071 0l4.8303 2.7913a4.4944 4.4944 0 0 1-.6765 8.1042v-5.6772a.79.79 0 0 0-.407-.667zm2.0107-3.0231l-.142-.0852-4.7735-2.7818a.7759.7759 0 0 0-.7854 0L9.409 9.2297V6.8974a.0662.0662 0 0 1 .0284-.0615l4.8303-2.7866a4.4992 4.4992 0 0 1 6.6802 4.66zM8.3065 12.863l-2.02-1.1638a.0804.0804 0 0 1-.038-.0567V6.0742a4.4992 4.4992 0 0 1 7.3757-3.4537l-.142.0805L8.704 5.459a.7948.7948 0 0 0-.3927.6813zm1.0976-2.3654l2.602-1.4998 2.6069 1.4998v2.9994l-2.5974 1.4997-2.6067-1.4997Z" />
  </svg>
);

const AnthropicIcon: React.FC<{ className?: string }> = ({ className }) => (
  <svg aria-hidden="true" className={className} fill="currentColor" viewBox="0 0 24 24">
    <path d="M17.3041 3.541h-3.6718l6.696 16.918H24Zm-10.6082 0L0 20.459h3.7442l1.3693-3.5527h7.0052l1.3693 3.5528h3.7442L10.5363 3.5409Zm-.3712 10.2232 2.2914-5.9456 2.2914 5.9456Z" />
  </svg>
);

const GitHubIcon: React.FC<{ className?: string }> = ({ className }) => (
  <svg aria-hidden="true" className={className} fill="currentColor" viewBox="0 0 24 24">
    <path d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61-.546-1.387-1.333-1.756-1.333-1.756-1.089-.745.084-.729.084-.729 1.205.084 1.838 1.237 1.838 1.237 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297 24 5.67 18.627.297 12 .297Z" />
  </svg>
);

const providers = {
  codex: {
    name: 'ChatGPT',
    description: 'Use your subscription for Codex.',
    Icon: OpenAIIcon,
    status: () => apiService.getCodexProviderStatus(),
    start: () => apiService.startCodexDeviceLogin(),
    poll: (id: string) => apiService.getCodexDeviceLogin(id),
    cancel: (id: string) => apiService.cancelCodexDeviceLogin(id),
  },
  anthropic: {
    name: 'Anthropic',
    description: 'Use your Claude subscription.',
    Icon: AnthropicIcon,
    status: () => apiService.getAnthropicProviderStatus(),
    cancel: (id: string) => apiService.cancelAnthropicOAuthLogin(id),
  },
  copilot: {
    name: 'GitHub Copilot',
    description: 'Use your Copilot subscription.',
    Icon: GitHubIcon,
    status: () => apiService.getCopilotProviderStatus(),
    start: () => apiService.startCopilotDeviceLogin(),
    poll: (id: string) => apiService.getCopilotDeviceLogin(id),
    cancel: (id: string) => apiService.cancelCopilotDeviceLogin(id),
  },
};

type Provider = keyof typeof providers;
const providerIds = Object.keys(providers) as Provider[];
type Login =
  | (DeviceLogin & { provider: 'codex' | 'copilot' })
  | (AnthropicOAuthLogin & { provider: 'anthropic' });

function ProviderRow({
  provider,
  connected,
  loginStarting,
  onConnect,
}: {
  provider: Provider;
  connected?: boolean;
  loginStarting: Provider | null;
  onConnect: () => void;
}) {
  const { name, description, Icon } = providers[provider];
  const loading = connected === undefined;
  const starting = loginStarting === provider;
  const action = connected ? 'Reconnect' : 'Connect';
  return (
    <article aria-label={name} className="provider-settings-provider">
      <div className="provider-settings-provider-icon" aria-hidden="true">
        <Icon className="h-4 w-4" />
      </div>
      <div className="provider-settings-provider-body">
        <div className="provider-settings-provider-copy">
          <h3>{name}</h3>
          <p>{description}</p>
        </div>
        <div className="provider-settings-provider-controls">
          <output className={cn('provider-settings-status', connected && 'is-connected')}>
            {loading ? (
              <>
                <Spinner className="provider-settings-status-spinner" />
                Checking
              </>
            ) : connected ? (
              <>
                <Check aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={2.2} />
                Connected
              </>
            ) : (
              'Not connected'
            )}
          </output>
          <button
            aria-label={`${action} ${name}`}
            className={cn(
              'panel-action-button provider-settings-provider-action',
              connected && 'is-reconnect'
            )}
            disabled={loading || loginStarting !== null}
            onClick={onConnect}
            type="button"
          >
            {starting ? <Spinner className="provider-settings-button-spinner" /> : null}
            {starting ? 'Connecting…' : action}
          </button>
        </div>
      </div>
    </article>
  );
}

function SignInLink({ url }: { url?: string }) {
  return (
    <li className="provider-device-step">
      <span className="provider-device-step-index" aria-hidden="true">
        1
      </span>
      <div className="provider-device-step-content">
        <span className="provider-device-step-label">Open this link</span>
        <a
          className="tool-action-link provider-device-link"
          href={url}
          rel="noreferrer"
          target="_blank"
        >
          <span>{formatProviderURL(url)}</span>
          <ExternalLink aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.9} />
        </a>
      </div>
    </li>
  );
}

interface ProviderSettingsDialogProps {
  onClose: () => void;
}

const ProviderSettingsDialog: React.FC<ProviderSettingsDialogProps> = ({ onClose }) => {
  const [connected, setConnected] = React.useState<Partial<Record<Provider, boolean>>>({});
  const [providerError, setProviderError] = React.useState<string | null>(null);
  const [login, setLogin] = React.useState<Login | null>(null);
  const [loginStarting, setLoginStarting] = React.useState<Provider | null>(null);
  const [anthropicCode, setAnthropicCode] = React.useState('');
  const [anthropicSubmitting, setAnthropicSubmitting] = React.useState(false);
  const [pollError, setPollError] = React.useState<string | null>(null);
  const dialogRef = React.useRef<HTMLDivElement | null>(null);
  const closeButtonRef = React.useRef<HTMLButtonElement | null>(null);

  const closeDialog = () => {
    if (login?.status === 'pending' && !(login.provider === 'anthropic' && anthropicSubmitting)) {
      void providers[login.provider].cancel(login.id).catch((error) => {
        console.error(`Failed to cancel ${login.provider} login`, error);
      });
    }
    onClose();
  };
  const closeOnEscape = React.useEffectEvent(closeDialog);

  React.useEffect(() => {
    let disposed = false;
    const checkStatus = async (provider: Provider) => {
      let isConnected = false;
      try {
        const status = await providers[provider].status();
        isConnected = status?.connected === true;
      } catch (error) {
        if (disposed) return;
        console.error(`Failed to load ${provider} provider status`, error);
        setProviderError(
          error instanceof Error ? error.message : 'Could not load provider status.'
        );
      }
      if (!disposed) setConnected((current) => ({ ...current, [provider]: isConnected }));
    };
    for (const provider of providerIds) void checkStatus(provider);
    return () => {
      disposed = true;
    };
  }, []);

  React.useEffect(() => {
    const previousFocus =
      document.activeElement instanceof HTMLElement && document.activeElement !== document.body
        ? document.activeElement
        : null;
    const focusTimer = window.setTimeout(() => closeButtonRef.current?.focus(), 0);
    const handleKeyDown = (event: KeyboardEvent) => {
      const dialog = dialogRef.current;
      if (!dialog) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        closeOnEscape();
      } else if (event.key === 'Tab') {
        trapTabFocus(event, dialog, { filter: (element) => element.getClientRects().length > 0 });
      }
    };

    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      window.clearTimeout(focusTimer);
      document.removeEventListener('keydown', handleKeyDown, true);
      previousFocus?.focus();
    };
  }, []);

  const updateLogin = React.useCallback((next: Login) => {
    if (next.status === 'connected') {
      setConnected((current) => ({ ...current, [next.provider]: true }));
      setLogin(null);
    } else {
      setLogin(next);
    }
  }, []);

  // Only a change of session should restart polling, not each pending response.
  const pendingDevice =
    login?.status === 'pending' && login.provider !== 'anthropic' ? login : null;
  const deviceProvider = pendingDevice?.provider;
  const deviceId = pendingDevice?.id;
  React.useEffect(() => {
    if (!deviceProvider || !deviceId) return;

    let disposed = false;
    const poll = async () => {
      try {
        const next = await providers[deviceProvider].poll(deviceId);
        if (disposed) return;
        updateLogin({ ...next, provider: deviceProvider });
        setPollError(null);
        if (next.status !== 'pending') return;
      } catch (error) {
        if (disposed) return;
        const status =
          typeof error === 'object' && error && 'status' in error ? Number(error.status) : 0;
        if (status >= 400 && status < 500 && status !== 429) {
          setLogin(
            (current) =>
              current && {
                ...current,
                status: 'failed',
                message:
                  error instanceof Error
                    ? error.message
                    : 'The device sign-in session is no longer available.',
              }
          );
          return;
        }
        console.error(`Failed to poll ${deviceProvider} device login`, error);
        setPollError('Connection status is temporarily unavailable. Still waiting…');
      }
      pollTimer = window.setTimeout(poll, DEVICE_LOGIN_POLL_INTERVAL);
    };

    let pollTimer = window.setTimeout(poll, DEVICE_LOGIN_POLL_INTERVAL);
    return () => {
      disposed = true;
      window.clearTimeout(pollTimer);
    };
  }, [deviceProvider, deviceId, updateLogin]);

  const startLogin = async (provider: Provider) => {
    setLoginStarting(provider);
    setProviderError(null);
    setPollError(null);
    try {
      if (provider === 'anthropic') {
        setAnthropicCode('');
        updateLogin({ ...(await apiService.startAnthropicOAuthLogin()), provider });
      } else {
        updateLogin({ ...(await providers[provider].start()), provider });
      }
    } catch (error) {
      console.error(`Failed to start ${provider} login`, error);
      setProviderError(
        error instanceof Error
          ? error.message
          : `Could not start ${providers[provider].name} sign-in.`
      );
    } finally {
      setLoginStarting(null);
    }
  };

  const completeAnthropicLogin = async () => {
    if (login?.provider !== 'anthropic' || !anthropicCode.trim()) return;
    setAnthropicSubmitting(true);
    setProviderError(null);
    try {
      const next = await apiService.completeAnthropicOAuthLogin(login.id, anthropicCode.trim());
      updateLogin({ ...next, provider: 'anthropic' });
      if (next.status === 'connected') setAnthropicCode('');
    } catch (error) {
      console.error('Failed to complete Anthropic OAuth login', error);
      setLogin({
        ...login,
        status: 'failed',
        message: error instanceof Error ? error.message : 'Could not complete Anthropic sign-in.',
      });
    } finally {
      setAnthropicSubmitting(false);
    }
  };

  const activeProviderName = login && providers[login.provider].name;

  return (
    <div className="new-chat-dialog-backdrop provider-settings-backdrop">
      <div
        aria-labelledby="provider-settings-title"
        aria-modal="true"
        className="provider-settings-dialog surface-panel"
        data-testid="provider-settings-dialog"
        ref={dialogRef}
        role="dialog"
        tabIndex={-1}
      >
        <header className="new-chat-context-header provider-settings-header">
          <h2 className="new-chat-context-title" id="provider-settings-title">
            Provider settings
          </h2>
          <button
            aria-label="Close provider settings"
            className="new-chat-context-close"
            onClick={closeDialog}
            ref={closeButtonRef}
            type="button"
          >
            <X className="h-4 w-4" strokeWidth={1.8} />
          </button>
        </header>

        <div className="provider-settings-content">
          {!login ? (
            <section className="provider-settings-list" aria-label="Providers">
              {providerIds.map((provider) => (
                <ProviderRow
                  key={provider}
                  provider={provider}
                  connected={connected[provider]}
                  loginStarting={loginStarting}
                  onConnect={() => void startLogin(provider)}
                />
              ))}
            </section>
          ) : pendingDevice ? (
            <section className="provider-device-flow" aria-label={`Connect ${activeProviderName}`}>
              <h3 className="provider-device-title">Connect {activeProviderName}</h3>
              <ol className="provider-device-steps">
                <SignInLink url={pendingDevice.verificationUrl} />
                <li className="provider-device-step">
                  <span className="provider-device-step-index" aria-hidden="true">
                    2
                  </span>
                  <div className="provider-device-step-content">
                    <span className="provider-device-step-label">Enter this code</span>
                    <output
                      aria-label={`${activeProviderName} device code`}
                      className="provider-device-code"
                    >
                      {pendingDevice.userCode}
                    </output>
                  </div>
                  <CopyButton
                    className="provider-device-step-action provider-device-code-copy"
                    content={pendingDevice.userCode || ''}
                    label="Copy device code"
                  />
                </li>
              </ol>

              <output className="provider-device-progress">
                <Spinner className="provider-device-status-spinner" />
                <span>{pollError || 'Waiting for sign-in…'}</span>
              </output>
            </section>
          ) : login.provider === 'anthropic' && login.status === 'pending' ? (
            <form
              aria-label="Connect Anthropic"
              className="provider-device-flow"
              onSubmit={(event) => {
                event.preventDefault();
                void completeAnthropicLogin();
              }}
            >
              <h3 className="provider-device-title">Connect Anthropic</h3>
              <ol className="provider-device-steps">
                <SignInLink url={login.authorizationUrl} />
                <li className="provider-device-step">
                  <span className="provider-device-step-index" aria-hidden="true">
                    2
                  </span>
                  <div className="provider-device-step-content">
                    <label
                      className="provider-device-step-label"
                      htmlFor="anthropic-authorization-code"
                    >
                      Paste the code
                    </label>
                    <input
                      aria-label="Anthropic authorization code"
                      autoComplete="off"
                      className="provider-auth-code-input"
                      disabled={anthropicSubmitting}
                      id="anthropic-authorization-code"
                      onChange={(event) => setAnthropicCode(event.target.value)}
                      placeholder="code#state"
                      spellCheck={false}
                      value={anthropicCode}
                    />
                  </div>
                  <button
                    aria-label="Complete Anthropic sign-in"
                    className="panel-action-button provider-device-step-action provider-auth-code-submit"
                    disabled={!anthropicCode.trim() || anthropicSubmitting}
                    type="submit"
                  >
                    {anthropicSubmitting ? (
                      <Spinner className="provider-settings-button-spinner" />
                    ) : (
                      'Connect'
                    )}
                  </button>
                </li>
              </ol>
            </form>
          ) : (
            <section
              className="provider-device-flow"
              aria-label={`${activeProviderName} sign-in failed`}
            >
              <h3 className="provider-device-title">Couldn’t connect {activeProviderName}</h3>
              <div className="provider-settings-error" role="alert">
                <CircleAlert aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
                <span>{login.message || 'Sign-in did not complete.'}</span>
              </div>
              <button
                className="panel-action-button provider-device-retry"
                disabled={loginStarting !== null}
                onClick={() => void startLogin(login.provider)}
                type="button"
              >
                {loginStarting !== null ? (
                  <Spinner className="provider-settings-button-spinner" />
                ) : null}
                {loginStarting !== null ? 'Connecting…' : 'Try again'}
              </button>
            </section>
          )}

          {providerError ? (
            <div className="provider-settings-error" role="alert">
              <CircleAlert aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
              <span>{providerError}</span>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
};

export default ProviderSettingsDialog;

const keys = /Mac|iPhone|iPad/.test(navigator.userAgent) ? '⌥⇧' : 'Alt+Shift+';

/** Puts dictated words at the cursor, spaced from the text around them. */
function insert(box, words) {
  const { value, selectionStart: start, selectionEnd: end } = box;
  const before = /\S$/.test(value.slice(0, start)) ? ' ' : '';
  const after = /^\S/.test(value.slice(end)) ? ' ' : '';
  box.setRangeText(before + words + after, start, end, 'end');
  box.focus();
}

/** Speaking instead of typing. `voice` is missing on older servers. */
export function createVoice({ React, Dot, Icon, voice, changed, converse }) {
  let offered = null; // what the server has and this page can use, once known
  let dictating = null; // aborts the dictation in progress
  let call = null; // the call in progress

  const problemWith = (kind) => (call ? 'End the call first.' : (offered[kind].reason ?? ''));

  /** Says why something cannot start, if it cannot. A disabled button has no tooltip on touch. */
  function isReady(chat, kind) {
    if (!offered?.[kind].enabled) return false;
    chat.refused = problemWith(kind);
    changed();
    return !chat.refused;
  }

  /** The user still has to check and send the words. */
  async function dictate(chat, box) {
    if (dictating || !isReady(chat, 'dictation')) return;
    dictating = new AbortController();
    try {
      const words = await voice.dictate({ signal: dictating.signal });
      if (words) insert(box, words);
      if (words) chat.draft = box.value;
    } catch (error) {
      chat.refused = error.message;
    }
    dictating = null;
    changed();
  }

  async function talk(chat) {
    if (dictating || !isReady(chat, 'calls')) return;
    const abort = new AbortController();
    const mine = { chat, end: () => abort.abort() };
    const update = (change) => {
      Object.assign(mine, change);
      changed();
    };
    call = mine;
    let problem = '';
    try {
      const onConnected = () => update({ connected: true });
      await converse(chat, { signal: abort.signal, onCall: update, onConnected });
    } catch (error) {
      if (error.name !== 'AbortError') problem = error.message;
    }
    chat.refused = problem;
    call = null;
    changed();
  }

  /** Runs when the panel opens. Closing it turns off the microphone, which must stay in sight. */
  function open() {
    voice?.status().then(
      (status) => {
        offered = status;
        changed();
      },
      () => {}
    );
    return () => {
      dictating?.abort();
      call?.end();
    };
  }

  /** The main composer's shortcuts, while the user is in the panel. */
  function onKeyDown(event, chat) {
    const { altKey, shiftKey, ctrlKey, metaKey, code, key, currentTarget, target } = event;
    if (!altKey || !shiftKey || ctrlKey || metaKey || event.nativeEvent.isComposing) return;
    // Option changes the key on macOS, so use the physical one as well.
    const is = (letter) => code === 'Key' + letter || key.toUpperCase() === letter;
    if (target.closest('dialog') || !(is('V') || is('R'))) return;
    event.preventDefault();
    if (event.repeat) return;
    if (is('R')) void talk(chat);
    else void dictate(chat, currentTarget.querySelector('textarea'));
  }

  function CallBar({ chat, show }) {
    if (!call) return null;
    const { connected, muted } = call;
    function toggleMute() {
      call.mute(!muted);
      call.muted = !muted;
      changed();
    }
    return (
      <fieldset className="jeeves-call" aria-label="Call">
        <output>
          {connected && !muted && <Dot />}
          {!connected ? 'Connecting…' : muted ? 'Microphone muted' : 'Listening'}
        </output>
        {chat !== call.chat && (
          <button type="button" onClick={() => show(call.chat)}>
            Show chat
          </button>
        )}
        <button type="button" disabled={!connected} onClick={toggleMute}>
          {muted ? 'Unmute' : 'Mute'}
        </button>
        <button type="button" onClick={call.end}>
          End call
        </button>
      </fieldset>
    );
  }

  const VoiceButton = ({ kind, icon, label, letter, onClick }) =>
    offered?.[kind].enabled && (
      <button
        type="button"
        className="composer-icon-button"
        aria-label={label}
        aria-keyshortcuts={'Alt+Shift+' + letter}
        aria-disabled={Boolean(problemWith(kind))}
        title={problemWith(kind) || label + ' (' + keys + letter + ')'}
        onMouseDown={(event) => event.preventDefault()} // The cursor stays where it is.
        onClick={onClick}
      >
        <Icon name={icon} size={16} />
      </button>
    );

  const VoiceButtons = ({ chat, input }) => (
    <>
      <VoiceButton
        kind="dictation"
        icon="mic"
        label="Dictate text"
        letter="V"
        onClick={() => void dictate(chat, input.current)}
      />
      <VoiceButton
        kind="calls"
        icon="talk"
        label="Talk"
        letter="R"
        onClick={() => void talk(chat)}
      />
    </>
  );

  const hasCalls = () => Boolean(offered?.calls.enabled);

  return { CallBar, VoiceButtons, hasCalls, onKeyDown, open };
}

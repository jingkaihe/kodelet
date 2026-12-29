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
export function createVoice({ React, Icon, voice, changed }) {
  let offered = null; // what the server has and this page can use, once known
  let dictating = null; // aborts the dictation in progress

  /** Says why dictation cannot start, if it cannot. A disabled button has no tooltip on touch. */
  function isReady(chat) {
    if (!offered?.dictation.enabled) return false;
    chat.refused = offered.dictation.reason ?? '';
    changed();
    return !chat.refused;
  }

  /** The user still has to check and send the words. */
  async function dictate(chat, box) {
    if (dictating || !isReady(chat)) return;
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

  /** Runs when the panel opens. Closing it turns off the microphone, which must stay in sight. */
  function open() {
    voice?.status().then(
      (status) => {
        offered = status;
        changed();
      },
      () => {}
    );
    return () => dictating?.abort();
  }

  /** The main composer's shortcut, while the user is in the panel. */
  function onKeyDown(event, chat) {
    const { altKey, shiftKey, ctrlKey, metaKey, code, key, currentTarget, target } = event;
    if (!altKey || !shiftKey || ctrlKey || metaKey || event.nativeEvent.isComposing) return;
    // Option changes the key on macOS, so use the physical one as well.
    if (target.closest('dialog') || !(code === 'KeyV' || key.toUpperCase() === 'V')) return;
    event.preventDefault();
    if (!event.repeat) void dictate(chat, currentTarget.querySelector('textarea'));
  }

  const DictateButton = ({ chat, input }) =>
    offered?.dictation.enabled && (
      <button
        type="button"
        className="composer-icon-button"
        aria-label="Dictate text"
        aria-keyshortcuts="Alt+Shift+V"
        aria-disabled={!offered.dictation.available}
        title={offered.dictation.reason ?? 'Dictate text (' + keys + 'V)'}
        onMouseDown={(event) => event.preventDefault()} // The cursor stays where it is.
        onClick={() => void dictate(chat, input.current)}
      >
        <Icon name="mic" size={16} />
      </button>
    );

  return { DictateButton, onKeyDown, open };
}

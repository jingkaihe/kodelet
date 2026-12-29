import { lexer } from 'marked';
import {
  agentsIn,
  currentStep,
  decode,
  describeStep,
  formatDetail,
  imagesIn,
  linkTarget,
  segments,
  summarize,
} from './core.js';
import { createImages } from './images.jsx';

/**
 * Draws messages with the main transcript's own classes, so that type, code, tables and tool
 * rows follow each theme. Those classes are outside the v1 plugin contract.
 */
export function createTranscript(React, look, openChat) {
  const icons = {
    back: 'M19 12H5m6-6-6 6 6 6',
    check: 'M5 12.5 10 17 19 7.5',
    chevron: 'm9 6 6 6-6 6',
    clip: 'm21.4 11.1-9.2 9.2a6 6 0 0 1-8.5-8.5l8.6-8.6A4 4 0 1 1 18 8.8l-8.6 8.6a2 2 0 0 1-2.8-2.8l8.5-8.5',
    clock: 'M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z',
    close: 'M6 6l12 12M18 6 6 18',
    copy: 'M9 9h10v11H9ZM5 15V4h10',
    dock: 'M3 4h18v16H3ZM14 4v16',
    float: 'M14 7V4H3v12h4M9 9h12v11H9Z',
    mic: 'M12 3a3 3 0 0 0-3 3v5a3 3 0 0 0 6 0V6a3 3 0 0 0-3-3ZM5.5 11a6.5 6.5 0 0 0 13 0M12 17.5V21',
    plus: 'M12 5v14M5 12h14',
    prompt: 'm6 8 4 4-4 4M13 16h5',
    send: 'M12 19V5m-6 6 6-6 6 6',
    stop: 'M7 7h10v10H7Z',
    talk: 'M3 10v4M7.5 6v12M12 3v18M16.5 7.5v9M21 10v4',
  };
  const Icon = ({ name, size = 17 }) => (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.9"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d={icons[name]} />
    </svg>
  );
  /**
   * Counts up while something works, at the pace of Kodelet's own spinner. Everything that keeps
   * moving steps from this, because a CSS animation, even of one small dot, has the browser and
   * the system redraw at every screen refresh. `calmPace` is for reduced motion; without it, the
   * count stays at 0.
   */
  function useSteps(working, calmPace) {
    const [step, setStep] = React.useState(0);
    React.useEffect(() => {
      const calm = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      const pace = calm ? calmPace : 125;
      if (!working || !pace) return undefined;
      const timer = setInterval(() => setStep((last) => last + 1), pace);
      return () => clearInterval(timer);
    }, [working, calmPace]);
    return step;
  }
  /** Fades out and in every 1.5 seconds, `lag` steps behind. */
  function Dot({ lag = 0 }) {
    const step = useSteps(true);
    const opacity = step ? 0.625 + 0.375 * Math.cos(((step - lag) * Math.PI) / 6) : 1;
    return <span style={{ opacity }} />;
  }
  /** Turns while something works, then closes around the outcome from wherever it had turned to. */
  function Ring({ working, children }) {
    const angle = (useSteps(working, 400) * 24) % 360;
    return (
      <span className={'jeeves-ring' + (working ? ' is-turning' : '')}>
        <svg viewBox="0 0 32 32" aria-hidden="true">
          <circle cx="16" cy="16" r="15" />
          <circle
            cx="16"
            cy="16"
            r="15"
            pathLength="100"
            style={{ transform: 'rotate(' + angle + 'deg)' }}
          />
        </svg>
        {children}
      </span>
    );
  }
  const { AddImages, Attached, Pictures } = createImages(React, Icon, Ring);

  // Decorative: the name or a label is always beside it.
  const Portrait = () => (
    <img className="jeeves-portrait" src={look.avatar.src} alt="" draggable={false} />
  );

  function CopyButton({ text, label }) {
    const [copied, setCopied] = React.useState(false);
    // Browsers only offer the clipboard to secure pages.
    if (!navigator.clipboard) return null;
    async function copy() {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    }
    return (
      <button
        type="button"
        className="copy-button jeeves-copy"
        aria-label={copied ? 'Copied' : label}
        title={label}
        onClick={copy}
      >
        <Icon name={copied ? 'check' : 'copy'} size={14} />
      </button>
    );
  }

  const ChatLink = ({ id, ...props }) => (
    <a
      href={'/c/' + id}
      onClick={(event) => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.button) return;
        event.preventDefault();
        openChat(id);
      }}
      {...props}
    />
  );

  function Link({ href, children }) {
    const target = linkTarget(href, window.location.origin);
    if (target.chat) return <ChatLink id={target.chat}>{children}</ChatLink>;
    if (!target.href) return children;
    return (
      <a href={target.href} target="_blank" rel="noreferrer noopener">
        {children}
      </a>
    );
  }

  /** Colors code with the page's own highlighter, when it has loaded one for the language. */
  function highlight(text, language) {
    const grammar = globalThis.Prism?.languages[language];
    if (typeof grammar !== 'object') return text;
    const paint = (token, index) =>
      typeof token === 'string' ? (
        token
      ) : (
        <span key={index} className={['token', token.type, token.alias].flat().join(' ')}>
          {[token.content].flat().map(paint)}
        </span>
      );
    return globalThis.Prism.tokenize(text, grammar).map(paint);
  }

  const Code = React.memo(({ text, language }) => (
    <div className="chat-code-block">
      <pre>
        <code>{highlight(text, language)}</code>
      </pre>
      <CopyButton label="Copy code" text={text} />
    </div>
  ));

  const tags = { paragraph: 'p', blockquote: 'blockquote', strong: 'strong', em: 'em', del: 'del' };

  // Build elements, never HTML, because models and agents write this text. Raw HTML shows as
  // text, and an image as its description, so that a reply cannot make the page fetch one.
  const render = (tokens) =>
    tokens.map((token, key) => {
      const children = token.tokens ? render(token.tokens) : decode(token.text ?? '');
      switch (token.type) {
        case 'hr':
        case 'br':
          return React.createElement(token.type, { key });
        case 'code':
          return (
            <Code key={key} text={token.text} language={token.lang?.toLowerCase().split(/\W/)[0]} />
          );
        case 'codespan':
          return <code key={key}>{children}</code>;
        case 'image':
          return decode(token.text) || 'Image';
        case 'link':
          return (
            <Link key={key} href={token.href}>
              {children}
            </Link>
          );
        case 'heading':
          return React.createElement('h' + Math.min(token.depth, 4), { key }, children);
        case 'list':
          return React.createElement(
            token.ordered ? 'ol' : 'ul',
            { key, start: token.ordered ? token.start : undefined },
            token.items.map((item, index) => (
              <li key={index}>
                {item.task && (item.checked ? '☑ ' : '☐ ')}
                {render(item.tokens)}
              </li>
            ))
          );
        case 'table': {
          const cells = (row, Cell) =>
            row.map((cell, index) => (
              <Cell key={index} align={token.align[index]}>
                {render(cell.tokens)}
              </Cell>
            ));
          return (
            <div className="chat-markdown-table-shell" key={key}>
              <table className="chat-markdown-table">
                <thead>
                  <tr>{cells(token.header, 'th')}</tr>
                </thead>
                <tbody>
                  {token.rows.map((row, index) => (
                    <tr key={index}>{cells(row, 'td')}</tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        }
        default:
          // Only HTML tokens have a block property.
          return React.createElement(
            token.block ? 'p' : (tags[token.type] ?? React.Fragment),
            { key },
            children
          );
      }
    });

  const Markdown = React.memo(({ text, breaks = false }) => (
    <div className="chat-prose">{render(lexer(text, { gfm: true, breaks }))}</div>
  ));

  const Bubble = ({ text, own }) => (
    <div className={'jeeves-bubble ' + (own ? 'is-own' : 'is-reply')}>
      <Markdown text={text} breaks={own} />
      <CopyButton label="Copy message" text={text} />
    </div>
  );

  const hasFailed = ({ result }) => result?.success === false;

  /** One thought or tool call, which opens to show it in full. */
  function Step({ item }) {
    const { name, text, input, result } = item;
    const { label, subject } = describeStep(item);
    return (
      <details>
        <summary>
          {label}
          {hasFailed(item) && <em>failed</em>}
          <span>{subject}</span>
        </summary>
        {name ? (
          <div className="chat-prose">
            {[input, result?.metadata?.output || result?.error]
              .map(formatDetail)
              .filter((detail) => detail && detail !== '{}')
              .map((detail, index) => (
                <Code key={index} text={detail} language="json" />
              ))}
          </div>
        ) : (
          <Markdown text={text} />
        )}
      </details>
    );
  }

  /**
   * Thoughts and tool calls, in a row like the main transcript's that opens to list them. It
   * names only the current step and then counts them, so that it stays on one line.
   */
  function Work({ items, live, asking }) {
    const failures = live ? 0 : items.filter(hasFailed).length;
    const failed = failures === items.length;
    const doing = asking ? 'Waiting for your answer…' : currentStep(items);
    return (
      <details className={'activity-card' + (failed ? ' activity-card-error' : '')}>
        <summary className="tool-summary">
          <span className="activity-marker">
            {live ? <Ring working /> : <Icon name={failed ? 'close' : 'check'} size={14} />}
          </span>
          <span className="tool-summary-text">{live ? doing : summarize(items)}</span>
          <span className="tool-summary-chevron">
            <Icon name="chevron" size={12} />
          </span>
          {failures > 0 && <span className="jeeves-failures">{failures} failed</span>}
        </summary>
        <div className="activity-detail-content jeeves-steps">
          {items.map((item, index) => (
            <Step key={index} item={item} />
          ))}
        </div>
      </details>
    );
  }

  const AgentCard = ({ id, title, status }) => (
    <ChatLink id={id} className={'jeeves-agent is-' + (status ?? 'working')}>
      <Ring working={!status}>
        {status ? (
          <Icon name={status === 'finished' ? 'check' : 'close'} size={14} />
        ) : (
          <Icon name="prompt" size={18} />
        )}
      </Ring>
      <span>
        <strong>{title}</strong>
        <small>{status ?? 'working…'}</small>
      </span>
      <Icon name="chevron" size={15} />
    </ChatLink>
  );

  /** Shows which images went to the agent above. */
  const Sent = ({ images }) =>
    images.length > 0 && (
      <div className="jeeves-sent">
        <small>{images.length === 1 ? 'Sent this image' : 'Sent these images'}</small>
        <Pictures images={images} />
      </div>
    );

  function Entry({ entry, agents, images, asking }) {
    if (entry.role === 'user')
      return (
        <div className={'jeeves-turn is-own' + (entry.pending ? ' is-pending' : '')}>
          <Pictures images={entry.images} />
          {entry.text && <Bubble own text={entry.text} />}
        </div>
      );
    if (entry.role === 'update')
      return entry.updates.map(({ id, title, status }) => (
        <p key={id} className="jeeves-note">
          <ChatLink id={id}>{title}</ChatLink> {status}
        </p>
      ));
    const list = segments(entry.parts);
    const last = list.at(-1);
    return (
      <div className="jeeves-turn">
        <Portrait />
        <div className="jeeves-messages">
          {list.map((segment, index) =>
            segment.work ? (
              <Work
                key={index}
                items={segment.work}
                live={entry.live && segment === last}
                asking={asking}
              />
            ) : (
              <Bubble key={index} text={segment.text} />
            )
          )}
          {agents.map(({ images: numbers = [], ...agent }) => (
            <React.Fragment key={agent.id}>
              <AgentCard {...agent} />
              <Sent images={numbers.map((number) => images.get(number)).filter(Boolean)} />
            </React.Fragment>
          ))}
          {entry.live && !last?.work && !last?.open && (
            <output
              className="jeeves-bubble is-reply jeeves-typing"
              aria-label={look.name + ' is working'}
            >
              <Dot />
              <Dot lag={2} />
              <Dot lag={4} />
            </output>
          )}
        </div>
      </div>
    );
  }

  function Transcript({ entries, asking }) {
    const agents = agentsIn(entries);
    const images = imagesIn(entries);
    return entries.map((entry, index) => (
      <Entry key={index} entry={entry} agents={agents[index]} images={images} asking={asking} />
    ));
  }

  return { AddImages, Attached, Dot, Icon, Portrait, Transcript };
}

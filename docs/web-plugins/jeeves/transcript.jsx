import { lexer } from 'marked';
import {
  agentOf,
  decode,
  formatDetail,
  linkTarget,
  outcomeOf,
  segments,
  stepOf,
  summarize,
} from './core.js';
import portrait from './jeeves.webp';

/** Holds back an unfinished line that is only a marker, which would briefly restyle the text. */
function settle(text) {
  const start = text.lastIndexOf('\n') + 1;
  const tail = text.slice(start);
  return tail.trim() && /^\s*(?:>\s*)*(?:[-+*=_]+|\d+[.)]|#{1,6})?\s*$/.test(tail)
    ? text.slice(0, start)
    : text;
}

/**
 * Draws messages with the main transcript's own classes, so that type, code, tables and tool
 * rows follow each theme. Those classes are outside the v1 plugin contract.
 */
export function createTranscript(React, { openChat, statusOf }) {
  const { useState } = React;

  const icons = {
    back: 'M19 12H5m6-6-6 6 6 6',
    check: 'M5 12.5 10 17 19 7.5',
    chevron: 'm9 6 6 6-6 6',
    clock: 'M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z',
    close: 'M6 6l12 12M18 6 6 18',
    copy: 'M9 9h10v11H9ZM5 15V4h10',
    plus: 'M12 5v14M5 12h14',
    send: 'M12 19V5m-6 6 6-6 6 6',
    stop: 'M7 7h10v10H7Z',
  };
  function Icon({ name, size = 17 }) {
    return (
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
  }

  // Decorative: the name or a label is always beside it.
  function Portrait() {
    return <img className="jeeves-portrait" src={portrait} alt="" draggable={false} />;
  }

  function CopyButton({ text, label, className }) {
    const [copied, setCopied] = useState(false);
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
        className={className}
        aria-label={copied ? 'Copied' : label}
        title={label}
        onClick={() => void copy().catch(() => {})}
      >
        <Icon name={copied ? 'check' : 'copy'} size={14} />
      </button>
    );
  }

  function ChatLink({ id, children, ...props }) {
    return (
      <a
        href={'/c/' + id}
        onClick={(event) => {
          if (event.metaKey || event.ctrlKey || event.shiftKey || event.button) return;
          event.preventDefault();
          openChat(id);
        }}
        {...props}
      >
        {children}
      </a>
    );
  }

  /** Colors code with the page's own highlighter, when it has loaded one for the language. */
  function highlight(text, language) {
    const prism = globalThis.Prism;
    const grammar = Object.hasOwn(prism?.languages ?? {}, language) && prism.languages[language];
    if (!grammar || typeof grammar !== 'object') return text;
    const paint = (token, index) =>
      typeof token === 'string' ? (
        token
      ) : (
        <span key={index} className={['token', token.type].concat(token.alias ?? []).join(' ')}>
          {[].concat(token.content).map(paint)}
        </span>
      );
    return prism.tokenize(text, grammar).map(paint);
  }

  const Code = React.memo(({ text, language = '' }) => (
    <div className="chat-code-block">
      <pre>
        <code>{highlight(text, language)}</code>
      </pre>
      <CopyButton className="jeeves-copy" label="Copy code" text={text} />
    </div>
  ));

  function inline(tokens = []) {
    return tokens.map((token, index) => {
      const children = token.tokens ? inline(token.tokens) : decode(token.text ?? '');
      switch (token.type) {
        case 'strong':
          return <strong key={index}>{children}</strong>;
        case 'em':
          return <em key={index}>{children}</em>;
        case 'del':
          return <del key={index}>{children}</del>;
        case 'codespan':
          return <code key={index}>{decode(token.text)}</code>;
        case 'br':
          return <br key={index} />;
        case 'link': {
          const target = linkTarget(token.href, window.location.origin);
          if (!target) return <React.Fragment key={index}>{children}</React.Fragment>;
          if (target.chat)
            return (
              <ChatLink key={index} id={target.chat}>
                {children}
              </ChatLink>
            );
          return (
            <a key={index} href={target.href} target="_blank" rel="noreferrer noopener">
              {children}
            </a>
          );
        }
        // Never fetch a remote image that a model chose.
        case 'image':
          return <React.Fragment key={index}>{token.text || 'Image'}</React.Fragment>;
        case 'html':
          return <React.Fragment key={index}>{token.raw}</React.Fragment>;
        default:
          return <React.Fragment key={index}>{children}</React.Fragment>;
      }
    });
  }

  function blocks(tokens) {
    return tokens.map((token, index) => {
      switch (token.type) {
        case 'space':
        case 'def':
          return null;
        case 'heading': {
          const Heading = 'h' + Math.min(token.depth, 4);
          return <Heading key={index}>{inline(token.tokens)}</Heading>;
        }
        case 'paragraph':
          return <p key={index}>{inline(token.tokens)}</p>;
        case 'code':
          return (
            <Code
              key={index}
              text={token.text}
              language={token.lang?.match(/^[\w-]+/)?.[0].toLowerCase()}
            />
          );
        case 'blockquote':
          return <blockquote key={index}>{blocks(token.tokens)}</blockquote>;
        case 'hr':
          return <hr key={index} />;
        case 'list': {
          const List = token.ordered ? 'ol' : 'ul';
          return (
            <List key={index} start={token.ordered ? token.start : undefined}>
              {token.items.map((item, at) => (
                <li key={at}>
                  {item.task && (item.checked ? '☑ ' : '☐ ')}
                  {blocks(item.tokens)}
                </li>
              ))}
            </List>
          );
        }
        case 'table':
          return (
            <div className="chat-markdown-table-shell" key={index}>
              <table className="chat-markdown-table">
                <thead>
                  <tr>
                    {token.header.map((cell, at) => (
                      <th key={at} align={token.align[at]}>
                        {inline(cell.tokens)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {token.rows.map((row, at) => (
                    <tr key={at}>
                      {row.map((cell, column) => (
                        <td key={column} align={token.align[column]}>
                          {inline(cell.tokens)}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        case 'text':
          return (
            <React.Fragment key={index}>
              {token.tokens ? inline(token.tokens) : decode(token.text)}
            </React.Fragment>
          );
        default:
          return <p key={index}>{token.raw}</p>;
      }
    });
  }

  const Markdown = React.memo(({ text, breaks, streaming }) => (
    <div className="chat-prose">
      {blocks(lexer(streaming ? settle(text) : text, { gfm: true, breaks: Boolean(breaks) }))}
    </div>
  ));

  function Bubble({ text, own, streaming }) {
    return (
      <div className={'jeeves-bubble ' + (own ? 'is-own' : 'is-his')}>
        <Markdown text={text} breaks={own} streaming={streaming} />
        {!streaming && <CopyButton className="jeeves-copy" label="Copy message" text={text} />}
      </div>
    );
  }

  /** A tool row like the main transcript's: a summary that opens to show the details. */
  function Row({ label, thoughts, status, children }) {
    const failed = status === 'failed';
    return (
      <details className={'activity-card' + (failed ? ' activity-card-error' : '')}>
        <summary className="tool-summary activity-summary">
          <span className="activity-marker" aria-hidden="true">
            {status === 'running' ? (
              <span className="jeeves-spinner" />
            ) : (
              <Icon name={failed ? 'close' : 'check'} size={14} />
            )}
          </span>
          <span className="jeeves-row-label tool-summary-text">
            {label}
            {thoughts && <span className="activity-run-thoughts">{thoughts}</span>}
            {failed && <span className="tool-summary-status"> failed</span>}
          </span>
          <span className="tool-summary-chevron" aria-hidden="true">
            <Icon name="chevron" size={12} />
          </span>
        </summary>
        <div className="activity-detail-content">{children}</div>
      </details>
    );
  }

  function Item({ item }) {
    if (item.type === 'thought') return <Markdown text={item.text} />;
    const input = formatDetail(item.input);
    const output = formatDetail(item.result?.metadata?.output || item.result?.error);
    return (
      <div className="chat-prose">
        <code>{item.name.toLowerCase()}</code>
        {input && <Code text={input} language="json" />}
        {output ? <Code text={output} language="json" /> : <p>No result yet.</p>}
      </div>
    );
  }

  function Work({ items }) {
    if (items.length === 1) {
      const [item] = items;
      return (
        <Row {...stepOf(item)}>
          <Item item={item} />
        </Row>
      );
    }
    return (
      <Row {...summarize(items)}>
        {items.map((item, index) => (
          <Row key={item.id ?? index} {...stepOf(item)}>
            <Item item={item} />
          </Row>
        ))}
      </Row>
    );
  }

  const outcomes = {
    running: 'Working…',
    finished: 'Finished',
    failed: 'Failed',
    stopped: 'Stopped',
    deleted: 'Deleted',
    lost: 'Lost contact',
  };

  function AgentCard({ id, title, status }) {
    return (
      <ChatLink id={id} className={'jeeves-agent is-' + status}>
        <span className="jeeves-agent-mark" aria-hidden="true">
          {status === 'running' ? (
            <span className="jeeves-spinner" />
          ) : (
            <Icon
              name={status === 'failed' || status === 'stopped' ? 'close' : 'check'}
              size={15}
            />
          )}
        </span>
        <span>
          <strong>{title}</strong>
          <small>{outcomes[status] ?? 'Agent'}</small>
        </span>
        <Icon name="chevron" size={15} />
      </ChatLink>
    );
  }

  function Typing() {
    return (
      <output className="jeeves-bubble is-his jeeves-typing" aria-label="Jeeves is working">
        <span />
        <span />
        <span />
      </output>
    );
  }

  function Reply({ entry, live, rest }) {
    const agents = new Map();
    for (const part of entry.parts) {
      const agent = part.type === 'tool' && agentOf(part);
      if (agent) agents.set(agent.id, agent);
    }
    return (
      <div className="jeeves-turn is-his">
        <Portrait />
        <div className="jeeves-messages">
          {segments(entry.parts).map((segment, index) =>
            segment.type === 'text' ? (
              <Bubble key={index} text={segment.text} streaming={live && segment.open} />
            ) : (
              <Work key={index} items={segment.items} />
            )
          )}
          {[...agents.values()].map((agent) => (
            <AgentCard
              key={agent.id}
              {...agent}
              status={outcomeOf(agent.id, rest) ?? statusOf(agent.id)}
            />
          ))}
          {live && !entry.parts.at(-1)?.open && <Typing />}
        </div>
      </div>
    );
  }

  function Entry({ entry, live, rest }) {
    if (entry.role === 'user')
      return (
        <div className={'jeeves-turn is-own' + (entry.pending ? ' is-pending' : '')}>
          <Bubble own text={entry.text} />
        </div>
      );
    if (entry.role === 'update')
      return entry.updates.map(({ id, title, status }) => (
        <p key={id} className={'jeeves-event is-' + status}>
          <ChatLink id={id}>{title}</ChatLink> {(outcomes[status] ?? status).toLowerCase()}
        </p>
      ));
    return <Reply entry={entry} live={live} rest={rest} />;
  }

  function Transcript({ entries, running, startedAt }) {
    const last = entries.length - 1;
    return (
      <>
        {startedAt && entries.length > 0 && (
          <p className="jeeves-event">
            <time dateTime={startedAt}>
              {new Date(startedAt).toLocaleString(undefined, {
                weekday: 'short',
                day: 'numeric',
                month: 'short',
                hour: '2-digit',
                minute: '2-digit',
              })}
            </time>
          </p>
        )}
        {entries.map((entry, index) => (
          <Entry
            key={index}
            entry={entry}
            live={running && index === last}
            rest={entries.slice(index + 1)}
          />
        ))}
      </>
    );
  }

  return { Icon, Portrait, Transcript };
}

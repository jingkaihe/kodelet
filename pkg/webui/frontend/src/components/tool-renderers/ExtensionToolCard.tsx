import { memo, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { readPanelTheme } from '../../features/panels/panelTheme';
import { getAppliedTheme, subscribeTheme } from '../../theme';
import type { ExtensionToolMetadata, ToolResult } from '../../types';

// A saved card is untrusted even if it came from a local runner. Unlike a
// project panel it has no bridge, no approved sites, and no host operations.
const policy =
  "default-src 'none'; base-uri 'none'; form-action 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:";

function documentForCard(html: string, result: ToolResult) {
  const meta = result.metadata as ExtensionToolMetadata;
  // Tool output can itself contain HTML. Keep it as data, including a literal
  // closing script tag or a JSON key named __proto__.
  const payload = JSON.stringify({
    theme: readPanelTheme(),
    result: {
      tool: meta.toolName || result.toolName,
      success: result.success,
      error: result.error,
      output: meta.output,
      data: meta.data,
    },
  }).replace(/</g, '\\u003c');
  return `<!doctype html><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${policy}">
<meta name="referrer" content="no-referrer">
<style>:where(body) { margin:0; display:flow-root; color:var(--kodelet-text); font:13px/1.5 var(--kodelet-font) }</style>
<script type="application/json" id="card-data">${payload}</script>
<script>(() => {
  const {theme, result} = JSON.parse(document.getElementById('card-data').textContent);
  window.kodelet = Object.freeze({result: Object.freeze(result)});
  const style = document.documentElement.style;
  style.colorScheme = theme.scheme;
  for (const [k,v] of Object.entries(theme)) style.setProperty('--kodelet-'+k, v);
  addEventListener('DOMContentLoaded', () => {
    new ResizeObserver(() => parent.postMessage({kodelet:'card-size', height:document.body.scrollHeight}, '*')).observe(document.body);
  });
})();</script>${html}`;
}

const ExtensionToolCard = memo(({ html, result }: { html: string; result: ToolResult }) => {
  const theme = useSyncExternalStore(subscribeTheme, getAppliedTheme);
  return <CardFrame key={theme.id} source={documentForCard(html, result)} tool={result.toolName} />;
});

export default ExtensionToolCard;

function CardFrame({ source, tool }: { source: string; tool: string }) {
  const frame = useRef<HTMLIFrameElement>(null);
  const [height, setHeight] = useState(160);
  const [replaced, setReplaced] = useState(false);
  // biome-ignore lint/correctness/useExhaustiveDependencies(source): New srcDoc content starts a new load, not a navigation by the card.
  useLayoutEffect(() => {
    const element = frame.current;
    if (!element || replaced) return;
    let loaded = false;
    const onLoad = () => {
      if (loaded) setReplaced(true);
      loaded = true;
    };
    // Accept only a bounded height from this opaque frame, never a command.
    const onSize = (event: MessageEvent) => {
      if (event.source !== element.contentWindow || event.data?.kodelet !== 'card-size') return;
      const next = event.data.height;
      if (Number.isFinite(next)) setHeight(Math.max(36, Math.min(480, Math.ceil(next))));
    };
    element.addEventListener('load', onLoad);
    window.addEventListener('message', onSize);
    return () => {
      element.removeEventListener('load', onLoad);
      window.removeEventListener('message', onSize);
    };
  }, [source, replaced]);
  if (replaced) return <p role="alert">The tool card tried to open another page.</p>;
  return (
    <iframe
      ref={frame}
      className="block w-full border-0"
      title={`${tool} result`}
      height={height}
      sandbox="allow-scripts"
      referrerPolicy="no-referrer"
      srcDoc={source}
    />
  );
}

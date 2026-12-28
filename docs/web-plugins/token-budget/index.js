// A standalone ES module. Use the host's React for elements and hooks.
export default function activate({ React, replace }) {
  const h = React.createElement;
  const numbers = new Intl.NumberFormat();

  replace('composer.footer', function Budget({ BuiltIn, data, actions }) {
    const [remaining, setRemaining] = React.useState(false);
    const { contextTokens: used, maxContextTokens: max, draft } = data;
    const known = used != null && max > 0;
    const budget = known
      ? remaining
        ? numbers.format(Math.max(0, max - used)) + ' tokens left'
        : numbers.format(used) + ' / ' + numbers.format(max) + ' tokens'
      : 'Waiting for usage';

    return h(React.Fragment, null,
      h(BuiltIn),
      h('div', {
        style: {
          display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: '8px',
          borderTop: '1px solid var(--sidebar-stroke-strong)', padding: '10px 8px 4px',
          font: '13px var(--font-heading)', color: 'var(--kodelet-muted)',
        },
      },
      h('strong', { style: { color: 'var(--kodelet-link)' } }, 'Token budget'),
      h('button', {
        type: 'button', disabled: !known, title: 'Toggle used or remaining tokens',
        onClick: () => setRemaining(!remaining),
      }, budget),
      h('button', {
        type: 'button', style: { marginLeft: 'auto' }, onClick: actions.focus,
        title: 'Return to draft',
      }, numbers.format(Array.from(draft).length) + ' characters')),
    );
  });
}

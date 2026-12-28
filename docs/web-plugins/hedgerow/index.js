import flowers from './flowers.webp';
import css from './hedgerow.css';
import meadow from './meadow.webp';

const named = (name) =>
  `Your name is ${name}. Introduce and refer to yourself as ${name}, not kodelet. ` +
  'Kodelet is the software you run on, so keep that name for its CLI, code and docs.';
const instructions = named('Wren');
// Started chats keep their instructions, and this assistant used to be called Jeeves.
const ours = [instructions, named('Jeeves')];

export default function activate({ React, replace, theme }) {
  replace('composer.footer', ({ data, actions, BuiltIn }) => {
    const mine = ours.includes(data.session?.instructions);
    // No dependency list: switching themes doesn't render the composer, but typing does.
    React.useEffect(() => {
      if (!actions.setSession) return;
      const selected = document.documentElement.dataset.themePreference === 'hedgerow';
      if (selected && !data.session) actions.setSession({ instructions });
      if (!selected && mine) actions.setSession(null);
    });
    return React.createElement(
      React.Fragment,
      null,
      React.createElement(BuiltIn),
      // Hide only our own text, so a chat's other instructions stay visible.
      mine && React.createElement('style', null, '.composer-instructions { display: none }')
    );
  });

  theme({
    name: 'hedgerow',
    label: 'Hedgerow',
    base: 'kodelet',
    colors: {
      background: '#f4ecd8',
      surface: '#ede3ca',
      elevated: '#fbf6e8',
      foreground: '#39331f',
      muted: '#5c533c',
      border: '#c9b98f',
      selection: '#e0d3aa',
      accent: '#55692f',
      onAccent: '#fbf6e8',
      link: '#455b2a',
      success: '#4c6b2f',
      warning: '#8a5a10',
      error: '#9b3d2a',
    },
    fonts: { heading: 'Gill Sans', body: 'Baskerville' },
    css: `:root { --hedgerow-meadow: url(${meadow}); --hedgerow-flowers: url(${flowers}) }\n${css}`,
  });
}

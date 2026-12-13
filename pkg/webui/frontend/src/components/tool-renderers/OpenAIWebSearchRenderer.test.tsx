import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { OpenAIWebSearchMetadata } from '../../types';
import OpenAIWebSearchRenderer from './OpenAIWebSearchRenderer';

describe('OpenAIWebSearchRenderer', () => {
  const renderSearch = (metadata: OpenAIWebSearchMetadata, toolInput?: string) => {
    const toolResult = { toolName: 'openai_web_search', success: true, metadata };
    return render(<OpenAIWebSearchRenderer toolInput={toolInput} toolResult={toolResult} />);
  };

  it('renders only additional queries and deduplicated links without cards', () => {
    const { container } = renderSearch(
      {
        action: 'search',
        queries: ['kodelet web ui search tool', 'kodelet search renderer'],
        sources: ['https://example.com/shared', 'https://example.com/source'],
        results: ['https://example.com/shared', 'https://example.com/result'],
      },
      '{"type":"search","query":"kodelet web ui search tool"}'
    );

    expect(screen.queryByText('kodelet web ui search tool')).not.toBeInTheDocument();
    expect(screen.getByText('Additional queries')).toBeInTheDocument();
    expect(screen.getByText('kodelet search renderer')).toBeInTheDocument();
    expect(screen.getByText('Links')).toBeInTheDocument();
    expect(screen.getAllByRole('link').map((link) => link.textContent)).toEqual([
      'https://example.com/shared',
      'https://example.com/source',
      'https://example.com/result',
    ]);
    expect(container.querySelector('.tool-kv-grid')).not.toBeInTheDocument();
  });

  it('does not repeat find-in-page targets already shown in the activity title', () => {
    renderSearch({
      action: 'find_in_page',
      url: 'https://example.com/docs',
      pattern: 'allowed_tools',
    });

    expect(screen.queryByText(/allowed_tools|example\.com/)).not.toBeInTheDocument();
    expect(screen.getByText('No additional details')).toBeInTheDocument();
  });

  it.each([
    ['{"type":"open_page","url":"https://example.com/story"}', 'No additional details'],
    [
      '{"type":"open_page","status":"completed"}',
      'OpenAI did not include the page URL for this open-page action.',
    ],
  ])('reports only missing URLs for open-page input %s', (input, expected) => {
    renderSearch({ action: 'open_page' }, input);

    expect(screen.queryByText('https://example.com/story')).not.toBeInTheDocument();
    expect(screen.getByText(expected)).toBeInTheDocument();
  });
});

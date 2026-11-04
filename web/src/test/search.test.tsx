// Search page: min length, debounced query + scope, highlight sanitising (em only), deep links, no results.
import { describe, it, expect } from 'vitest';
import { act, waitFor, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import SearchPage from '../pages/search/Page';
import { server } from './server';
import { API, renderWithProviders, trackRequests } from './utils';

const SEARCH_PATH = '/search';

function renderSearch(route = '/search') {
  return renderWithProviders(<SearchPage />, { route, path: '/search' });
}

function lastSearchParams(tracker: ReturnType<typeof trackRequests>) {
  const last = tracker.calls('GET', SEARCH_PATH).at(-1);
  return last ? new URL(last.url).searchParams : null;
}

describe('search page', () => {
  it('asks for at least two characters and does not query for one', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderSearch();
    expect(screen.getByText('min 2 chars')).toBeInTheDocument();
    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'К');
    // wait past the 300 ms debounce so a stray query would have fired
    await act(() => new Promise((r) => setTimeout(r, 400)));
    expect(tracker.calls('GET', SEARCH_PATH)).toHaveLength(0);
    expect(screen.getByText('min 2 chars')).toBeInTheDocument();
  });

  it('queries the API with the debounced text and the default scope', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderSearch();
    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'КТЖ');
    await waitFor(() => expect(tracker.calls('GET', SEARCH_PATH).length).toBeGreaterThan(0));
    const params = lastSearchParams(tracker);
    expect(params?.get('q')).toBe('КТЖ');
    expect(params?.get('scope')).toBe('all');
  });

  it('renders case hits as links with <em> highlights preserved', async () => {
    const user = userEvent.setup();
    const { container } = renderSearch();
    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'КТЖ');
    const link = await screen.findByRole('link', { name: /Договор/ });
    expect(link).toHaveAttribute('href', '/cases/c1');
    expect(container.querySelector('em')).toHaveTextContent('КТЖ');
  });

  it('does not render unexpected markup from highlights (only <em> survives)', async () => {
    server.use(
      http.get(`${API}/search`, () =>
        HttpResponse.json({
          items: [{ type: 'case', case_id: 'c1', highlight: '<img src=x onerror="window.__pwned=1"><em>КТЖ</em><script>window.__pwned=2</script>' }],
          next_cursor: null,
          total_estimate: 1,
        }),
      ),
    );
    const user = userEvent.setup();
    const { container } = renderSearch();
    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'КТЖ');
    await screen.findByRole('link', { name: /КТЖ/ });
    expect(container.querySelector('img')).toBeNull();
    expect(container.querySelector('script')).toBeNull();
    expect(container.querySelector('em')).toHaveTextContent('КТЖ');
    expect((window as unknown as { __pwned?: number }).__pwned).toBeUndefined();
  });

  it('shows a no-results hint when the API returns nothing', async () => {
    const user = userEvent.setup();
    server.use(http.get(`${API}/search`, () => HttpResponse.json({ items: [], next_cursor: null, total_estimate: 0 })));
    renderSearch();
    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'zzzz');
    expect(await screen.findByText(/No results/)).toBeInTheDocument();
  });

  it('switching scope sends the chosen scope to the API', async () => {
    const user = userEvent.setup();
    const tracker = trackRequests();
    renderSearch();
    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'КТЖ');
    await screen.findByRole('link', { name: /Договор/ });
    await user.click(screen.getByRole('tab', { name: 'pages' }));
    await waitFor(() => expect(lastSearchParams(tracker)?.get('scope')).toBe('pages'));
  });

  it('page hits deep-link to the document with the query as hl', async () => {
    const user = userEvent.setup();
    server.use(
      http.get(`${API}/search`, () =>
        HttpResponse.json({
          items: [{ type: 'page', document_id: 'd1', page_no: 3, highlight: 'текст <em>КТЖ</em>' }],
          next_cursor: null,
          total_estimate: 1,
        }),
      ),
    );
    renderSearch();
    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'КТЖ');
    const link = await screen.findByRole('link', { name: /p\.3/ });
    expect(link).toHaveAttribute('href', `/documents/d1?hl=${encodeURIComponent('КТЖ')}`);
  });

  it('reads initial query and scope from the URL', async () => {
    const tracker = trackRequests();
    renderSearch('/search?q=%D0%9A%D0%A2%D0%96&scope=cases');
    expect(screen.getByRole('textbox', { name: 'Поиск' })).toHaveValue('КТЖ');
    await waitFor(() => expect(lastSearchParams(tracker)?.get('scope')).toBe('cases'));
  });
});

import { it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import Queries from './Queries.svelte';
import { query } from '../../../tests/fixtures';
it('filters independent classifications and searches normalized text', async () => {
  render(Queries, {
    queries: [
      query,
      {
        ...query,
        fingerprint: { ...query.fingerprint, text: 'SELECT ? FROM orders' },
        slow: true,
        anomalous: true,
      },
    ],
    onSelect: vi.fn(),
  });
  await fireEvent.click(screen.getByRole('button', { name: /^Slow/ }));
  expect(screen.getByText('SELECT')).toBeInTheDocument();
  expect(screen.queryByText(/FROM users/)).not.toBeInTheDocument();
  await fireEvent.input(screen.getByRole('textbox', { name: 'Search query fingerprints' }), {
    target: { value: 'missing' },
  });
  expect(screen.getByText('No matching queries')).toBeInTheDocument();
});
it('renders empty state and treats SQL text as text', () => {
  const { unmount } = render(Queries, { queries: [], onSelect: vi.fn() });
  expect(screen.getByText('Waiting for the first query')).toBeInTheDocument();
  unmount();
  render(Queries, {
    queries: [
      { ...query, fingerprint: { ...query.fingerprint, text: '<img src=x onerror=alert(1)>' } },
    ],
    onSelect: vi.fn(),
  });
  expect(document.querySelector('img')).toBeNull();
  expect(screen.getByText('<img src=x onerror=alert(1)>')).toBeInTheDocument();
});

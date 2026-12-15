import { it, expect, vi } from 'vitest';
import { render, fireEvent } from '@testing-library/svelte';
import VirtualQueryTable from './VirtualQueryTable.svelte';
import { query } from '../../../tests/fixtures';

it('renders a bounded viewport instead of a thousand DOM rows', async () => {
  const onBrowse = vi.fn();
  const queries = Array.from({ length: 1000 }, (_, index) => ({
    ...query,
    sequence: String(index + 1),
  }));
  const { container } = render(VirtualQueryTable, { queries, onSelect: vi.fn(), onBrowse });
  expect(container.querySelector('table')).toHaveAttribute('aria-rowcount', '1001');
  expect(container.querySelectorAll('tbody tr[aria-rowindex]').length).toBeLessThan(25);

  await fireEvent.scroll(container.querySelector('.virtual-scroll')!, {
    target: { scrollTop: 640 },
  });
  expect(onBrowse).toHaveBeenCalled();
  expect(
    Number(container.querySelector('tbody tr[aria-rowindex]')?.getAttribute('aria-rowindex'))
  ).toBeGreaterThan(2);
  expect(container.querySelectorAll('tbody tr[aria-rowindex]').length).toBeLessThan(25);
});

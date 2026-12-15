import { describe, it, expect } from 'vitest';
import { duration, uptime, percentile } from './format';
describe('operator formatting', () => {
  it.each([
    [null, '—'],
    [0, '0 ms'],
    [0.001, '<0.01 ms'],
    [1.234, '1.23 ms'],
    [91.23, '91.2 ms'],
    [1200, '1.2 s'],
  ])('formats duration %s', (input, output) =>
    expect(duration(input as number | null)).toBe(output)
  );
  it('handles uptime boundaries and empty samples', () => {
    expect(uptime(59)).toBe('59s');
    expect(uptime(3601)).toBe('1h 0m');
    expect(uptime(86401)).toBe('1d 0h');
    expect(percentile([], 0.95)).toBeNull();
    expect(percentile([8, 1, 3], 0.95)).toBe(8);
  });
});

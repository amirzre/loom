import { it, expect, vi } from 'vitest';
import { ApiClient, ApiError } from './client';
import { overview } from '../../../tests/fixtures';
it('authenticates data requests without putting credentials in URLs or storage', async () => {
  const fetcher = vi
    .fn<typeof fetch>()
    .mockImplementation(async () => new Response(JSON.stringify(overview), { status: 200 }));
  const client = new ApiClient(fetcher);
  await client.signIn('private-token');
  const [path, options] = fetcher.mock.calls[0];
  expect(path).toBe('/api/v1/overview');
  expect(options?.headers).toEqual({ Authorization: 'Bearer private-token' });
  expect(options?.credentials).toBe('omit');
  expect(localStorage.length).toBe(0);
  expect(sessionStorage.length).toBe(0);
  client.clear();
  await client.overview();
  expect(fetcher.mock.lastCall?.[1]?.headers).toEqual({ Authorization: 'Bearer ' });
});
it('clears rejected credentials and returns safe errors', async () => {
  const fetcher = vi
    .fn<typeof fetch>()
    .mockImplementation(async () => new Response('private server detail', { status: 401 }));
  const client = new ApiClient(fetcher);
  await expect(client.signIn('bad token')).rejects.toBeInstanceOf(ApiError);
  expect(fetcher).not.toHaveBeenCalled();
  await expect(client.signIn('valid-format')).rejects.toThrow(
    'Your access token was not accepted.'
  );
  await client.overview().catch(() => {});
  expect(fetcher.mock.lastCall?.[1]?.headers).toEqual({ Authorization: 'Bearer ' });
});

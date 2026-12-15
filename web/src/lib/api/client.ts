import type { Overview } from './types';

/** Request timeout applied to every admin API call. */
const REQUEST_TIMEOUT_MS = 8000;

/** Wire grammar shared with the server's Bearer token validation. */
const TOKEN_PATTERN = /^[A-Za-z0-9._~+/-]+={0,}$/;

/** Factory used to open the query WebSocket; injectable for tests. */
export type SocketFactory = (url: string, protocols: string[]) => WebSocket;

/** Safe error carrying only the HTTP status, never server-provided details. */
export class ApiError extends Error {
  constructor(public readonly status: number) {
    super(
      status === 401
        ? 'Your access token was not accepted.'
        : status === 429
          ? 'The server is busy. Please try again in a moment.'
          : 'Could not reach the Loom instance.'
    );
  }
}

/**
 * Small admin API client. The token is kept in memory only and is sent as a
 * Bearer header; it is never written to storage or placed in a URL.
 */
export class ApiClient {
  private token = '';

  constructor(
    private readonly fetcher: typeof fetch = (...args) => fetch(...args),
    private readonly socketFactory: SocketFactory = (url, protocols) =>
      new WebSocket(url, protocols)
  ) {}

  /** Validates and stores a token, confirming it by loading the overview. */
  async signIn(token: string): Promise<Overview> {
    if (!TOKEN_PATTERN.test(token) || token.length > 72) {
      throw new ApiError(401);
    }

    this.token = token;
    try {
      return await this.overview();
    } catch (error) {
      this.clear();
      throw error;
    }
  }

  /** Forgets the in-memory token. */
  clear(): void {
    this.token = '';
  }

  /** Issues one authenticated GET request and maps failures to safe errors. */
  private async request<T>(path: string, signal?: AbortSignal): Promise<T> {
    const timeout = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
    const response = await this.fetcher(path, {
      headers: { Authorization: `Bearer ${this.token}` },
      cache: 'no-store',
      credentials: 'omit',
      signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
    });

    if (!response.ok) {
      throw new ApiError(response.status);
    }
    return response.json() as Promise<T>;
  }

  /** Fetches aggregate dashboard statistics. */
  overview(signal?: AbortSignal): Promise<Overview> {
    return this.request<Overview>('/api/v1/overview', signal);
  }

  /**
   * Opens the authenticated live query stream. Browsers cannot attach an
   * Authorization header to WebSocket requests, so the token travels in a
   * base64url subprotocol and never appears in the URL or storage.
   */
  openQueryStream(cursor: string, instance: string): WebSocket {
    const url = new URL('/api/v1/ws/queries', window.location.href);
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
    url.searchParams.set('after', cursor);
    if (instance) {
      url.searchParams.set('instance', instance);
    }

    const credential = btoa(this.token).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
    return this.socketFactory(url.toString(), ['loom.queries.v1', `loom.bearer.${credential}`]);
  }
}

/** Shared browser client used by the dashboard stores and components. */
export const api = new ApiClient();

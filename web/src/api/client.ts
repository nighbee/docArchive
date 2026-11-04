// src/api/client.ts
// Assumptions: Fiber backend at /api/v1 (same-origin in prod, proxied in dev).
// openapi-fetch wrapper: in-memory access token, single-flight 401->refresh retry once,
// X-Request-Id passthrough, Problem{code} errors, ETag store + If-Match helper, cursor helper.
import createClient, { type Middleware } from 'openapi-fetch';
import type { paths, components } from './schema';

export type Problem = components['schemas']['Problem'];

export class ApiError extends Error {
  status: number;
  code: string;
  requestId?: string;
  errors?: Problem['errors'];
  detail?: string;
  constructor(status: number, problem: Problem) {
    super(problem.title || problem.code || `HTTP ${status}`);
    this.name = 'ApiError';
    this.status = status;
    this.code = problem.code ?? 'unknown';
    this.requestId = problem.request_id;
    this.errors = problem.errors;
    this.detail = problem.detail;
  }
}

const BASE_URL =
  (import.meta.env.VITE_API_BASE_URL as string | undefined) ?? '/api/v1';

// ---- token store (memory only, never localStorage) ----
let accessToken: string | null = null;
export function setAccessToken(t: string | null) {
  accessToken = t;
}
export function getAccessToken() {
  return accessToken;
}

function newRequestId(): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) return crypto.randomUUID();
  return `req-${Date.now()}-${Math.floor(Math.random() * 1e9)}`;
}

// ---- ETag store: Map<resourceUrl, etag> ----
const etagStore = new Map<string, string>();
export function getEtag(url: string): string | undefined {
  return etagStore.get(url);
}
/** ETag for a resource whose stored key ends with `suffix` (keys include the API base path). */
export function findEtag(suffix: string): string | undefined {
  for (const [k, v] of etagStore) if (k === suffix || k.endsWith(suffix)) return v;
  return undefined;
}
export function setEtag(url: string, etag: string | null) {
  if (!etag) return;
  etagStore.set(url, etag);
}
export function clearEtags() {
  etagStore.clear();
}

const authMiddleware: Middleware = {
  async onRequest({ request }) {
    if (accessToken) request.headers.set('Authorization', `Bearer ${accessToken}`);
    if (!request.headers.has('X-Request-Id')) request.headers.set('X-Request-Id', newRequestId());
    return request;
  },
  async onResponse({ request, response }) {
    const etag = response.headers.get('ETag');
    if (etag && request.method === 'GET') {
      try {
        const u = new URL(request.url);
        setEtag(u.pathname + u.search, etag);
      } catch {
        /* ignore */
      }
    }
    return response;
  },
};

export const rawClient = createClient<paths>({ baseUrl: BASE_URL });
rawClient.use(authMiddleware);

// Single-flight refresh: concurrent 401s share one POST /auth/refresh (cookie).
let refreshPromise: Promise<boolean> | null = null;
async function doRefresh(): Promise<boolean> {
  if (!refreshPromise) {
    refreshPromise = (async () => {
      try {
        const res = await fetch(`${BASE_URL}/auth/refresh`, {
          method: 'POST',
          credentials: 'include',
          headers: { 'X-Request-Id': newRequestId() },
        });
        if (!res.ok) return false;
        const body = (await res.json()) as components['schemas']['TokenResponse'];
        setAccessToken(body.access_token);
        return true;
      } catch {
        return false;
      } finally {
        refreshPromise = null;
      }
    })();
  }
  return refreshPromise;
}

export interface RequestOptions extends RequestInit {
  params?: { query?: Record<string, unknown>; path?: Record<string, string | number> };
}

function buildUrl(path: string, params?: RequestOptions['params']): string {
  let url = `${BASE_URL}${path}`;
  if (params?.path) {
    for (const [k, v] of Object.entries(params.path)) {
      url = url.replace(`{${k}}`, encodeURIComponent(String(v)));
    }
  }
  if (params?.query) {
    const qs = new URLSearchParams();
    for (const [k, v] of Object.entries(params.query)) {
      if (v === undefined || v === null || v === '') continue;
      qs.set(k, String(v));
    }
    const s = qs.toString();
    if (s) url += `?${s}`;
  }
  return url;
}

async function parseOrThrow<T>(res: Response): Promise<T> {
  if (res.status === 204) return undefined as T;
  const etag = res.headers.get('ETag');
  if (etag) {
    try {
      const u = new URL(res.url);
      setEtag(u.pathname + u.search, etag);
    } catch {
      /* ignore */
    }
  }
  if (!res.ok) {
    let problem: Problem = { status: res.status, code: 'unknown', title: res.statusText };
    try {
      problem = (await res.json()) as Problem;
    } catch {
      /* keep default */
    }
    if (!problem.code) {
      problem.code =
        res.status === 401
          ? 'unauthorized'
          : res.status === 412
            ? 'precondition_failed'
            : res.status === 423
              ? 'account_locked'
              : res.status === 428
                ? 'precondition_required'
                : res.status === 429
                  ? 'rate_limited'
                  : 'unknown';
    }
    throw new ApiError(res.status, problem);
  }
  const ct = res.headers.get('content-type') ?? '';
  if (ct.includes('json')) return (await res.json()) as T;
  return (await res.text()) as unknown as T;
}

/** Core request: auth header + X-Request-Id + single-flight 401->refresh retry once + Retry-After passthrough. */
export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { params, ...init } = options;
  const url = buildUrl(path, params);
  const headers = new Headers(init.headers);
  if (accessToken) headers.set('Authorization', `Bearer ${accessToken}`);
  if (!headers.has('X-Request-Id')) headers.set('X-Request-Id', newRequestId());
  if (init.body && typeof init.body === 'object' && !(init.body instanceof FormData)) {
    headers.set('Content-Type', 'application/json');
  }
  let res = await fetch(url, { ...init, headers, credentials: 'include' });
  if (res.status === 401 && !path.includes('/auth/')) {
    const ok = await doRefresh();
    if (ok) {
      const retryHeaders = new Headers(headers);
      if (accessToken) retryHeaders.set('Authorization', `Bearer ${accessToken}`);
      retryHeaders.set('X-Request-Id', newRequestId());
      res = await fetch(url, { ...init, headers: retryHeaders, credentials: 'include' });
      // refresh_reused / revoked refresh -> force logout handled by caller (auth context listens to 401 codes)
    }
  }
  return parseOrThrow<T>(res);
}

export const api = {
  get: <T>(path: string, opts?: RequestOptions) => request<T>(path, { ...opts, method: 'GET' }),
  post: <T>(path: string, body?: unknown, opts?: RequestOptions) =>
    request<T>(path, { ...opts, method: 'POST', body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body) }),
  patch: <T>(path: string, body: unknown, opts?: RequestOptions & { ifMatch?: string }) => {
    const headers = new Headers(opts?.headers);
    if (opts?.ifMatch) headers.set('If-Match', opts.ifMatch);
    return request<T>(path, { ...opts, method: 'PATCH', headers, body: JSON.stringify(body) });
  },
  put: (url: string, body: Blob | ArrayBuffer, contentType: string) =>
    fetch(url, { method: 'PUT', body, headers: { 'Content-Type': contentType } }),
  del: <T>(path: string, opts?: RequestOptions) => request<T>(path, { ...opts, method: 'DELETE' }),
};

/** PATCH helper that pulls current ETag from store; throws 428-style ApiError when missing. */
export function patchWithEtag<T>(resourceUrl: string, body: unknown): Promise<T> {
  const etag = etagStore.get(resourceUrl);
  if (!etag) {
    throw new ApiError(428, {
      status: 428,
      code: 'precondition_required',
      title: 'ETag required',
      detail: 'Resource not fetched yet; GET before PATCH.',
    });
  }
  return api.patch<T>(resourceUrl, body, { ifMatch: etag });
}

/** Cursor list helper: follows next_cursor until exhausted or page limit. */
export async function fetchAllPages<T>(
  path: string,
  baseQuery: Record<string, unknown> = {},
  maxPages = 20,
): Promise<T[]> {
  const out: T[] = [];
  let cursor: string | undefined;
  for (let i = 0; i < maxPages; i++) {
    const page = await api.get<{ items: T[]; next_cursor: string | null }>(path, {
      params: { query: { ...baseQuery, cursor } },
    });
    out.push(...page.items);
    if (!page.next_cursor) break;
    cursor = page.next_cursor;
  }
  return out;
}

export type CursorPage<T> = { items: T[]; next_cursor: string | null };

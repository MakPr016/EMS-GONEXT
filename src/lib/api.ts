"use client";

// Browser API client for the Go backend.
//  - JSON in/out, same-origin cookies.
//  - On 401 it performs ONE silent refresh (deduplicated: concurrent callers in a tab share a
//    single in-flight refresh) and retries the request once.
//  - Only attempts a refresh when the gn_signed_in hint cookie says a session may exist.

export type ApiErrorBody = { code: string; message: string; field?: string; requestId?: string };

export class ApiError extends Error {
  status: number;
  code: string;
  field?: string;
  requestId?: string;
  constructor(status: number, body: ApiErrorBody) {
    super(body.message);
    this.status = status;
    this.code = body.code;
    this.field = body.field;
    this.requestId = body.requestId;
  }
}

export function hasSessionHint(): boolean {
  return typeof document !== "undefined" && document.cookie.split("; ").some((c) => c === "gn_signed_in=1");
}

let refreshing: Promise<boolean> | null = null;

/** Attempts a silent refresh once per tab at a time. Resolves true on success. */
export function refreshSession(): Promise<boolean> {
  if (!hasSessionHint()) return Promise.resolve(false);
  if (!refreshing) {
    refreshing = fetch("/api/auth/refresh", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
    })
      .then((r) => r.ok)
      .catch(() => false)
      .finally(() => {
        // allow a later refresh once this one settles
        setTimeout(() => (refreshing = null), 0);
      });
  }
  return refreshing;
}

type Options = { method?: string; body?: unknown; retry?: boolean; headers?: Record<string, string> };

export async function api<T = unknown>(path: string, opts: Options = {}): Promise<T> {
  const method = opts.method ?? (opts.body === undefined ? "GET" : "POST");
  const res = await fetch(path, {
    method,
    credentials: "same-origin",
    headers: {
      ...(opts.body === undefined && method === "GET" ? {} : { "Content-Type": "application/json" }),
      ...opts.headers,
    },
    body: opts.body === undefined ? (method === "GET" ? undefined : "{}") : JSON.stringify(opts.body),
  });
  if (res.status === 401 && opts.retry !== false && !path.startsWith("/api/auth/refresh")) {
    if (await refreshSession()) return api<T>(path, { ...opts, retry: false });
  }
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) {
    throw new ApiError(res.status, data?.error ?? { code: "http_" + res.status, message: res.statusText || "Request failed" });
  }
  return data as T;
}

/** Sends a file as the raw request body (image uploads). Same refresh-and-retry as api(). */
export async function apiUpload<T = unknown>(path: string, file: Blob, retry = true): Promise<T> {
  const res = await fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": file.type || "application/octet-stream" },
    body: file,
  });
  if (res.status === 401 && retry && (await refreshSession())) return apiUpload<T>(path, file, false);
  const text = await res.text();
  let data: { error?: ApiErrorBody } = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    // non-JSON error page (e.g. a proxy's 413)
  }
  if (!res.ok) {
    throw new ApiError(res.status, data?.error ?? { code: "http_" + res.status, message: res.status === 413 ? "That file is too large" : res.statusText || "Upload failed" });
  }
  return data as T;
}

export type User = {
  id: string;
  email: string;
  name: string;
  phone?: string;
  emailVerified: boolean;
  isSuperAdmin: boolean;
  canCreateEvents: boolean;
  totpEnabled: boolean;
  totpRequired: boolean;
};

/** Mirrors internal/httpx.SafeNext: same-site absolute paths only. */
export function safeNext(next: string | null | undefined): string {
  if (!next || next[0] !== "/" || next[1] === "/" || next[1] === "\\") return "/";
  if (/[\\\u0000-\u001f\u007f]/.test(next)) return "/";
  return next;
}

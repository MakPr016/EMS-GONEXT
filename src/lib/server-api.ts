import "server-only";
import { cookies } from "next/headers";
import { apiURL, forwardedFor } from "@/lib/api-base";

// Server-side calls to the Go API from React Server Components. Forwards the caller's cookies so
// the API applies the caller's identity and permissions. Call only from request-time code
// (after `await connection()`), never from a cached scope.

export type ServerResult<T> = { ok: true; data: T } | { ok: false; status: number; code: string };

export async function serverApi<T>(path: string): Promise<ServerResult<T>> {
  const jar = await cookies();
  const res = await fetch(apiURL(path), {
    headers: { cookie: jar.toString(), ...(await forwardedFor()) },
    cache: "no-store",
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) return { ok: false, status: res.status, code: body?.error?.code ?? "error" };
  return { ok: true, data: body as T };
}

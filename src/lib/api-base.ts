import "server-only";
import { headers } from "next/headers";

// Where server components reach the Go API. INTERNAL_APP_URL (e.g. http://127.0.0.1:3000) keeps
// these calls off the public reverse proxy, which would overwrite X-Forwarded-For with this
// server's own address; it defaults to APP_URL.
export function apiURL(path: string): URL {
  const base = process.env.INTERNAL_APP_URL || process.env.APP_URL;
  if (!base) throw new Error("APP_URL is not set");
  return new URL(path, base);
}

/**
 * The visitor's X-Forwarded-For, to pass on so per-IP rate limits apply to the visitor rather
 * than to this server (every visitor would otherwise share one bucket). The Go API trusts the
 * header only from loopback and TRUSTED_PROXY_CIDRS peers. Request-time code only.
 */
export async function forwardedFor(): Promise<Record<string, string>> {
  const xff = (await headers()).get("x-forwarded-for");
  return xff ? { "x-forwarded-for": xff } : {};
}

import type { NextConfig } from "next";
import policy from "./internal/csp/policy.json";

// Content-Security-Policy for public, cacheable pages. The directive list is shared with the Go
// proxy (internal/csp), which sends the nonce variant on /manage, /my, /admin and /orders; those
// paths are excluded here so a response never carries two policies. See SECURITY.md.
const isDev = process.env.NODE_ENV === "development";
const https = (process.env.APP_URL ?? "").startsWith("https://");
const turnstile = Boolean(process.env.NEXT_PUBLIC_TURNSTILE_SITE_KEY);

function publicPolicy(): string {
  const d: Record<string, string[]> = {};
  for (const [k, v] of Object.entries(policy.base)) d[k] = [...v];
  if (turnstile) for (const [k, v] of Object.entries(policy.turnstile)) d[k] = [...(d[k] ?? []), ...v];
  d["script-src"].push("'unsafe-inline'");
  if (isDev) d["script-src"].push("'unsafe-eval'");
  const parts = Object.entries(d).map(([k, v]) => `${k} ${v.join(" ")}`);
  if (https) parts.push("upgrade-insecure-requests");
  return parts.join("; ");
}

const nextConfig: NextConfig = {
  /* config options here */
  cacheComponents: true,
  partialPrefetching: true,
  experimental: {
    goRoutes: true,
    agentUpgrade: false,
    // Integrity hashes on build-time script chunks (public pages run with 'unsafe-inline').
    sri: { algorithm: "sha256" },
  },
  poweredByHeader: false,
  // Order matters: when several entries set the same header on a path, the later one wins, so
  // the check-in camera override comes after the global Permissions-Policy.
  async headers() {
    const deny = "camera=(), microphone=(), geolocation=(), payment=(self)";
    return [
      {
        source: "/:path*",
        headers: [
          { key: "Permissions-Policy", value: deny },
          { key: "Strict-Transport-Security", value: "max-age=63072000; includeSubDomains" },
          { key: "X-Content-Type-Options", value: "nosniff" },
          { key: "Referrer-Policy", value: "strict-origin-when-cross-origin" },
          { key: "X-Frame-Options", value: "DENY" },
          { key: "Cross-Origin-Opener-Policy", value: "same-origin" },
        ],
      },
      {
        // Everything except the proxy's nonce paths and the API (JSON, files).
        source: "/((?!manage|my|admin|orders|api|_next).*)",
        headers: [{ key: "Content-Security-Policy", value: publicPolicy() }],
      },
      {
        source: "/manage/events/:id/checkin",
        headers: [{ key: "Permissions-Policy", value: deny.replace("camera=()", "camera=(self)") }],
      },
    ];
  },
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
};

export default nextConfig;

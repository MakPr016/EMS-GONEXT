import "server-only";
import { cacheLife, cacheTag } from "next/cache";
import { apiURL, forwardedFor } from "@/lib/api-base";
import type { Availability, PublicEvent } from "@/lib/events";

// Public event data, cached at runtime (plan A1.6). Callers must `await connection()` first so
// these never run during `next build`: the Go API is not reachable at build time.
//
// Cached for ~60 s and tagged, so the Go service's revalidate call (/api/ops/revalidate) makes
// edits visible immediately.

// Cached helpers run at most once a minute per key, so they are keyed on this server's address.

export type Upcoming = { events: PublicEvent[]; nextCursor?: string };

export async function getUpcomingEvents(): Promise<Upcoming> {
  "use cache";
  cacheLife({ stale: 30, revalidate: 60, expire: 3600 });
  cacheTag("events");
  const res = await fetch(apiURL("/api/events"));
  if (!res.ok) throw new Error(`events list: HTTP ${res.status}`);
  return (await res.json()) as Upcoming;
}

export type EventLookup = { ok: true; event: PublicEvent } | { ok: false };

export async function getPublicEvent(slug: string): Promise<EventLookup> {
  "use cache";
  cacheLife({ stale: 30, revalidate: 60, expire: 3600 });
  cacheTag("events", `event:${slug}`);
  if (!/^[a-z0-9][a-z0-9-]{1,98}[a-z0-9]$/.test(slug)) return { ok: false };
  const res = await fetch(apiURL(`/api/events/${slug}`));
  if (res.status === 404) return { ok: false };
  if (!res.ok) throw new Error(`event ${slug}: HTTP ${res.status}`);
  const body = (await res.json()) as { event: PublicEvent };
  return { ok: true, event: body.event };
}

/** Seats and registration state: never cached. */
export async function getAvailability(slug: string): Promise<Availability | null> {
  const res = await fetch(apiURL(`/api/events/${slug}/availability`), { cache: "no-store", headers: await forwardedFor() });
  if (!res.ok) return null;
  return (await res.json()) as Availability;
}

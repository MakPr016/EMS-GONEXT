import { timingSafeEqual } from "node:crypto";
import { revalidateTag } from "next/cache";

// POST /api/ops/revalidate — called by the Go event service after publish/edit/cancel/delete/
// restore. Go route handlers cannot call revalidateTag themselves, so this is the one TS route.
//
// Auth: `x-revalidate-secret: $REVALIDATE_SECRET` (constant-time compare after a length check).
// Body (≤ 1 KB): {"tags": ["events", "event:<slug>"], "expire"?: 0}. Only tags matching
// TAG_PATTERN are accepted. Default profile "max" (stale-while-revalidate: the next visitor still
// gets the old copy while it refreshes); "expire": 0 makes the next request wait for fresh data,
// which the event service uses so a cancelled or deleted event is never shown as live.

const MAX_BODY = 1024;
const TAG_PATTERN = /^(events|event:[a-z0-9-]{1,100})$/;

function secretMatches(given: string | null): boolean {
  const expected = process.env.REVALIDATE_SECRET ?? "";
  if (!given || expected.length < 32) return false;
  const a = Buffer.from(given);
  const b = Buffer.from(expected);
  return a.length === b.length && timingSafeEqual(a, b);
}

function notFound() {
  return Response.json({ error: { code: "not_found", message: "Not found" } }, { status: 404 });
}

export async function POST(request: Request) {
  if (!secretMatches(request.headers.get("x-revalidate-secret"))) return notFound();

  const declared = Number(request.headers.get("content-length") ?? "0");
  if (declared > MAX_BODY) {
    return Response.json({ error: { code: "payload_too_large" } }, { status: 413 });
  }
  const raw = await request.text();
  if (raw.length > MAX_BODY) {
    return Response.json({ error: { code: "payload_too_large" } }, { status: 413 });
  }

  let tags: unknown;
  let expire: unknown;
  try {
    ({ tags, expire } = JSON.parse(raw) as { tags?: unknown; expire?: unknown });
  } catch {
    return Response.json({ error: { code: "bad_request" } }, { status: 400 });
  }
  if (
    !Array.isArray(tags) ||
    tags.length === 0 ||
    tags.length > 10 ||
    !tags.every((t): t is string => typeof t === "string" && TAG_PATTERN.test(t))
  ) {
    return Response.json({ error: { code: "invalid_tags" } }, { status: 400 });
  }

  if (expire !== undefined && expire !== 0) {
    return Response.json({ error: { code: "invalid_expire" } }, { status: 400 });
  }
  const profile = expire === 0 ? { expire: 0 } : "max";
  for (const tag of tags) revalidateTag(tag, profile);
  return Response.json({ revalidated: tags, immediate: expire === 0 });
}

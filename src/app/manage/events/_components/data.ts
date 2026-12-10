import "server-only";
import { cache } from "react";
import type { ManageEvent } from "@/lib/events";
import { serverApi } from "@/lib/server-api";

/** The event as its team sees it; deduplicated per request (layout + page). */
export const getManagedEvent = cache(async (id: string) => {
  if (!/^[0-9a-f]{24}$/.test(id)) return { ok: false as const, status: 404, code: "not_found" };
  return serverApi<{ event: ManageEvent }>(`/api/manage/events/${id}`);
});

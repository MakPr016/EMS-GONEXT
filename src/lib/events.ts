// Event types (mirroring internal/events JSON) and formatting helpers shared by server and
// client components.

export type Venue = { name: string; address: string; mapUrl?: string };
export type CoverUrls = { mediaId: string; lg: string; md: string; og: string };
export type EventStatus = "draft" | "published" | "cancelled";
export type EventRole = "admin" | "coordinator" | "superadmin";

export type PublicEvent = {
  id: string;
  slug: string;
  title: string;
  summary: string;
  descriptionMd?: string;
  cover: CoverUrls | null;
  venue: Venue | null;
  online: boolean;
  status: EventStatus;
  startsAt: string;
  endsAt: string;
  timezone: string;
  pricePaise: number;
  currency: string;
  cancelReason?: string;
};

export type Availability = {
  status: EventStatus;
  seatsLeft: number;
  soldOut: boolean;
  registrationOpen: boolean;
  opensAt?: string;
  ended: boolean;
  maxPerOrder: number;
  pricePaise: number;
};

export type Capabilities = {
  editDetails: boolean;
  editSales: boolean;
  changeState: boolean;
  manageTeam: boolean;
  restore: boolean;
};

export type ManageEvent = {
  id: string;
  slug: string;
  title: string;
  summary: string;
  descriptionMd: string;
  cover: CoverUrls | null;
  venue: Venue | null;
  onlineUrl: string;
  status: EventStatus;
  everPublished: boolean;
  startsAt: string;
  endsAt: string;
  startsAtLocal: string;
  endsAtLocal: string;
  timezone: string;
  pricePaise: number;
  currency: string;
  capacity: number;
  soldCount: number;
  reservedCount: number;
  maxPerOrder: number;
  maxPerUser: number;
  regOpensAtLocal: string;
  regClosesAtLocal: string;
  version: number;
  createdAt: string;
  updatedAt: string;
  publishedAt?: string;
  cancelledAt?: string;
  cancelReason?: string;
  deletedAt?: string;
  deleteReason?: string;
  role: EventRole;
  can: Capabilities;
};

export type ManageListItem = {
  id: string;
  slug: string;
  title: string;
  status: EventStatus;
  startsAt: string;
  timezone: string;
  cover: CoverUrls | null;
  capacity: number;
  soldCount: number;
  role: EventRole;
  deletedAt?: string;
};

export type Member = { userId: string; name: string; email: string; role: "admin" | "coordinator"; addedAt: string };

export type Change = { field: string; from?: unknown; to?: unknown };

export type RevisionItem = {
  version: number;
  action: string;
  actorId?: string;
  actorName?: string;
  at: string;
  changes: Change[];
  reason?: string;
  snapshot?: Record<string, unknown>;
};

export type Job = {
  id: string;
  kind: "notify_event_changed" | "cancel_event_fanout" | string;
  status: "queued" | "running" | "done" | "failed";
  progress?: { done: number; total: number };
  createdAt: string;
  finishedAt?: string;
  lastError?: string;
};

const inr = new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", maximumFractionDigits: 2, minimumFractionDigits: 0 });

/** "Free" or "₹1,499". */
export function formatPrice(paise: number): string {
  return paise === 0 ? "Free" : inr.format(paise / 100);
}

/** Rupees text ("1499.50") → paise, or null when invalid. */
export function rupeesToPaise(text: string): number | null {
  const t = text.trim().replace(/,/g, "");
  if (t === "") return 0;
  if (!/^\d+(\.\d{1,2})?$/.test(t)) return null;
  const [whole, frac = ""] = t.split(".");
  return Number(whole) * 100 + Number((frac + "00").slice(0, 2));
}

export function paiseToRupees(paise: number): string {
  if (paise === 0) return "0";
  const r = paise / 100;
  return Number.isInteger(r) ? String(r) : r.toFixed(2);
}

function parts(iso: string, timeZone: string, opts: Intl.DateTimeFormatOptions) {
  return new Intl.DateTimeFormat("en-IN", { timeZone, ...opts }).format(new Date(iso));
}

/** "Sat, 20 Dec 2026 · 6:30 pm – 9:30 pm IST" (spans days when needed). */
export function formatWhen(startsAt: string, endsAt: string, timeZone: string): string {
  const day: Intl.DateTimeFormatOptions = { weekday: "short", day: "numeric", month: "short", year: "numeric" };
  const time: Intl.DateTimeFormatOptions = { hour: "numeric", minute: "2-digit" };
  const sameDay = parts(startsAt, timeZone, { dateStyle: "short" }) === parts(endsAt, timeZone, { dateStyle: "short" });
  const zone = parts(endsAt, timeZone, { timeZoneName: "short" }).split(" ").pop();
  if (sameDay) {
    return `${parts(startsAt, timeZone, day)} · ${parts(startsAt, timeZone, time)} – ${parts(endsAt, timeZone, time)} ${zone}`;
  }
  return `${parts(startsAt, timeZone, day)}, ${parts(startsAt, timeZone, time)} – ${parts(endsAt, timeZone, day)}, ${parts(endsAt, timeZone, time)} ${zone}`;
}

/** Short date for cards: "20 Dec" plus weekday and time. */
export function formatCardDate(startsAt: string, timeZone: string) {
  return {
    month: parts(startsAt, timeZone, { month: "short" }).toUpperCase(),
    day: parts(startsAt, timeZone, { day: "numeric" }),
    line: parts(startsAt, timeZone, { weekday: "short", hour: "numeric", minute: "2-digit", timeZoneName: "short" }),
  };
}

export const statusLabel: Record<EventStatus, string> = { draft: "Draft", published: "Published", cancelled: "Cancelled" };
export const roleLabel: Record<EventRole, string> = { admin: "Admin", coordinator: "Coordinator", superadmin: "Super-admin" };

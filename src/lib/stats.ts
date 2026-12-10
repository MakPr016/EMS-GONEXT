// Mirrors internal/stats.

export type EventStats = {
  capacity: number;
  sold: number;
  reserved: number;
  tickets: { valid: number; checkedIn: number; cancelled: number };
  revenuePaise: number;
  refundDuePaise: number;
  refundOrders: number;
  orders: Record<string, number>;
  ticketsBySource: Record<string, number>;
  daily: { date: string; tickets: number; revenuePaise: number }[];
  checkins: { hour: string; count: number }[];
  invoices: Record<string, number>;
  timezone: string;
};

export type EventRow = {
  id: string;
  title: string;
  slug: string;
  status: string;
  startsAt: string;
  timezone: string;
  capacity: number;
  sold: number;
  checkedIn: number;
  revenuePaise: number;
  refundDuePaise: number;
  refundOrders: number;
};

export type Overview = {
  events: EventRow[];
  totals: EventRow;
  platform?: { users: number; events: number; published: number };
};

export type RefundRow = {
  orderNo: string;
  status: string;
  eventId: string;
  eventTitle: string;
  buyerName: string;
  buyerEmail: string;
  amountPaise: number;
  duePaise: number;
  refundReason: string;
  paymentId?: string;
  source: string;
  paidAt?: string;
};

export type Cached<T> = T & { computedAt: string; stale: boolean };

const MAX_DAYS = 60;

/** Fills the days without sales between the first sale and the last (at most 60 days). */
export function fillDays(daily: EventStats["daily"]): EventStats["daily"] {
  if (daily.length === 0) return [];
  const byDate = new Map(daily.map((d) => [d.date, d]));
  const out: EventStats["daily"] = [];
  const day = new Date(`${daily[0].date}T00:00:00Z`);
  const last = new Date(`${daily[daily.length - 1].date}T00:00:00Z`);
  while (day <= last) {
    const key = day.toISOString().slice(0, 10);
    out.push(byDate.get(key) ?? { date: key, tickets: 0, revenuePaise: 0 });
    day.setUTCDate(day.getUTCDate() + 1);
  }
  return out.slice(-MAX_DAYS);
}

/** Fills the hours without check-ins between the first and the last. */
export function fillHours(hours: EventStats["checkins"]): EventStats["checkins"] {
  if (hours.length === 0) return [];
  const byHour = new Map(hours.map((h) => [h.hour, h]));
  const out: EventStats["checkins"] = [];
  const t = new Date(`${hours[0].hour}:00Z`);
  const last = new Date(`${hours[hours.length - 1].hour}:00Z`);
  while (t <= last && out.length < 72) {
    const key = t.toISOString().slice(0, 13) + ":00";
    out.push(byHour.get(key) ?? { hour: key, count: 0 });
    t.setUTCHours(t.getUTCHours() + 1);
  }
  return out;
}

export function shortDate(iso: string): string {
  const [, m, d] = iso.split("-").map(Number);
  return `${d} ${["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"][m - 1]}`;
}

export function hourLabel(key: string): string {
  const h = Number(key.slice(11, 13));
  const suffix = h < 12 ? "am" : "pm";
  return `${h % 12 === 0 ? 12 : h % 12} ${suffix}`;
}

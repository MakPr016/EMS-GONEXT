import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { ColumnChart } from "@/components/column-chart";
import { formatPrice } from "@/lib/events";
import { orderStatusLabel, type OrderStatus } from "@/lib/orders";
import { serverApi } from "@/lib/server-api";
import { fillDays, fillHours, hourLabel, shortDate, type EventStats } from "@/lib/stats";

export const metadata: Metadata = { title: "Stats" };
export const instant = false;

const sourceLabel: Record<string, string> = { web: "Bought online", admin: "Issued by admins", recovered: "Recovered after restore" };
const invoiceLabel: Record<string, string> = { issued: "Issued", pending_number: "Being numbered", void: "Voided" };

export default async function EventStatsPage({ params }: PageProps<"/manage/events/[id]/stats">) {
  const { id } = await params;
  const r = await serverApi<{ stats: EventStats; computedAt: string; stale: boolean }>(`/api/manage/events/${id}/stats`);
  if (!r.ok) {
    if (r.status === 404) notFound();
    return <p className="text-muted-foreground">Stats couldn&apos;t be loaded ({r.code}).</p>;
  }
  const s = r.data.stats;
  const admitted = s.tickets.valid + s.tickets.checkedIn;
  const days = fillDays(s.daily);
  const hours = fillHours(s.checkins);
  return (
    <div className="max-w-5xl">
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Tile label="Tickets sold" value={`${s.sold.toLocaleString("en-IN")}`} note={`of ${s.capacity.toLocaleString("en-IN")} · ${s.reserved} held`} />
        <Tile
          label="Checked in"
          value={s.tickets.checkedIn.toLocaleString("en-IN")}
          note={admitted ? `${Math.round((s.tickets.checkedIn / admitted) * 100)}% of ${admitted.toLocaleString("en-IN")}` : "no valid tickets"}
        />
        <Tile label="Revenue" value={formatPrice(s.revenuePaise)} note="confirmed orders" />
        <Tile
          label="Refunds due"
          value={formatPrice(s.refundDuePaise)}
          note={`${s.refundOrders} order${s.refundOrders === 1 ? "" : "s"}`}
          alert={s.refundOrders > 0}
        />
      </div>

      <div className="mt-6 grid gap-4 lg:grid-cols-2">
        <ColumnChart
          title={`Tickets sold per day (${s.timezone})`}
          unit="tickets"
          empty="No sales yet."
          points={days.map((d) => ({ key: d.date, label: shortDate(d.date), value: d.tickets, detail: formatPrice(d.revenuePaise) }))}
        />
        <ColumnChart
          title={`Check-ins per hour (${s.timezone})`}
          unit="check-ins"
          empty="Nobody has checked in yet."
          points={hours.map((h) => ({ key: h.hour, label: hourLabel(h.hour), value: h.count, detail: shortDate(h.hour.slice(0, 10)) }))}
        />
      </div>

      <div className="mt-6 grid gap-4 md:grid-cols-3">
        <Breakdown
          title="Orders"
          rows={Object.entries(s.orders)
            .sort((a, b) => b[1] - a[1])
            .map(([k, n]) => [orderStatusLabel[k as OrderStatus] ?? k, n])}
          empty="No orders yet."
        />
        <Breakdown
          title="Tickets"
          rows={[
            ...Object.entries(s.ticketsBySource).map(([k, n]): [string, number] => [sourceLabel[k] ?? k, n]),
            ...(s.tickets.cancelled ? [["Cancelled", s.tickets.cancelled] as [string, number]] : []),
          ]}
          empty="No tickets yet."
        />
        <Breakdown
          title="Invoices"
          rows={Object.entries(s.invoices).map(([k, n]) => [invoiceLabel[k] ?? k, n])}
          empty="No invoices (free tickets don't get one)."
        />
      </div>
      <p className="mt-4 text-mono-label text-muted-foreground">
        Updated {new Date(r.data.computedAt).toLocaleTimeString("en-IN", { hour: "numeric", minute: "2-digit" })}
        {r.data.stale ? " · refreshing, reload in a moment" : " · refreshes every minute"}
      </p>
    </div>
  );
}

function Tile({ label, value, note, alert }: { label: string; value: string; note: string; alert?: boolean }) {
  return (
    <div className="rounded-lg border border-border p-4">
      <p className="text-mono-label text-muted-foreground">{label}</p>
      <p className="mt-1 text-2xl font-semibold tabular-nums">{value}</p>
      <p className={alert ? "mt-1 text-xs text-destructive" : "mt-1 text-xs text-muted-foreground"}>{note}</p>
    </div>
  );
}

function Breakdown({ title, rows, empty }: { title: string; rows: [string, number][]; empty: string }) {
  return (
    <div className="rounded-lg border border-border p-4">
      <p className="text-sm font-medium">{title}</p>
      {rows.length === 0 ? (
        <p className="mt-2 text-sm text-muted-foreground">{empty}</p>
      ) : (
        <dl className="mt-2 divide-y divide-border text-sm">
          {rows.map(([k, n]) => (
            <div key={k} className="flex justify-between py-1.5">
              <dt className="text-muted-foreground">{k}</dt>
              <dd className="tabular-nums">{n.toLocaleString("en-IN")}</dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  );
}

import type { Metadata } from "next";
import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { formatCardDate, formatPrice, statusLabel, type EventStatus } from "@/lib/events";
import { serverApi } from "@/lib/server-api";
import type { Overview } from "@/lib/stats";

export const metadata: Metadata = { title: "Stats" };
export const instant = false;

export default async function OverviewPage() {
  const r = await serverApi<{ overview: Overview; computedAt: string; stale: boolean }>("/api/manage/stats");
  if (!r.ok) return <p className="text-muted-foreground">Stats couldn&apos;t be loaded ({r.code}).</p>;
  const { events, totals, platform } = r.data.overview;
  return (
    <div>
      <Link href="/manage" className="text-mono-label text-muted-foreground hover:text-foreground">
        ← All events
      </Link>
      <h1 className="mt-3 text-4xl">Stats</h1>
      <p className="mt-1 text-sm text-muted-foreground">
        {platform ? "Every event on the platform" : "Events you're on the team of"} (deleted events excluded).
      </p>
      <div className="mt-6 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Tile label="Tickets sold" value={totals.sold.toLocaleString("en-IN")} note={`of ${totals.capacity.toLocaleString("en-IN")} seats`} />
        <Tile label="Checked in" value={totals.checkedIn.toLocaleString("en-IN")} note="across all events" />
        <Tile label="Revenue" value={formatPrice(totals.revenuePaise)} note="confirmed orders" />
        <Tile
          label="Refunds due"
          value={formatPrice(totals.refundDuePaise)}
          note={totals.refundOrders ? `${totals.refundOrders} orders · see Refunds` : "none"}
          alert={totals.refundOrders > 0}
          href={totals.refundOrders ? "/manage/refunds" : undefined}
        />
      </div>
      {platform ? (
        <p className="mt-3 text-sm text-muted-foreground">
          Platform: {platform.users.toLocaleString("en-IN")} accounts · {platform.events.toLocaleString("en-IN")} events (
          {platform.published.toLocaleString("en-IN")} published)
        </p>
      ) : null}
      {events.length === 0 ? (
        <p className="mt-8 text-muted-foreground">No events yet.</p>
      ) : (
        <div className="mt-8 overflow-x-auto rounded-lg border border-border">
          <table className="w-full text-sm">
            <thead className="bg-muted/40 text-left text-mono-label text-muted-foreground">
              <tr>
                <th className="px-4 py-2 font-normal">Event</th>
                <th className="px-4 py-2 text-right font-normal">Sold</th>
                <th className="px-4 py-2 text-right font-normal">Checked in</th>
                <th className="px-4 py-2 text-right font-normal">Revenue</th>
                <th className="px-4 py-2 text-right font-normal">Refunds due</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border tabular-nums">
              {events.map((e) => {
                const d = formatCardDate(e.startsAt, e.timezone);
                return (
                  <tr key={e.id}>
                    <td className="px-4 py-3">
                      <Link href={`/manage/events/${e.id}/stats`} className="font-medium hover:underline">
                        {e.title}
                      </Link>
                      <p className="mt-0.5 flex items-center gap-2 text-xs text-muted-foreground">
                        {d.day} {d.month}
                        {e.status !== "published" ? <Badge variant="secondary">{statusLabel[e.status as EventStatus] ?? e.status}</Badge> : null}
                      </p>
                    </td>
                    <td className="px-4 py-3 text-right">
                      {e.sold.toLocaleString("en-IN")} <span className="text-muted-foreground">/ {e.capacity.toLocaleString("en-IN")}</span>
                    </td>
                    <td className="px-4 py-3 text-right">{e.checkedIn.toLocaleString("en-IN")}</td>
                    <td className="px-4 py-3 text-right">{formatPrice(e.revenuePaise)}</td>
                    <td className={e.refundOrders ? "px-4 py-3 text-right text-destructive" : "px-4 py-3 text-right text-muted-foreground"}>
                      {e.refundOrders ? formatPrice(e.refundDuePaise) : "—"}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <p className="mt-4 text-mono-label text-muted-foreground">
        Updated {new Date(r.data.computedAt).toLocaleTimeString("en-IN", { hour: "numeric", minute: "2-digit" })}
        {r.data.stale ? " · refreshing, reload in a moment" : " · refreshes every minute"}
      </p>
    </div>
  );
}

function Tile({ label, value, note, alert, href }: { label: string; value: string; note: string; alert?: boolean; href?: string }) {
  const body = (
    <>
      <p className="text-mono-label text-muted-foreground">{label}</p>
      <p className="mt-1 text-2xl font-semibold tabular-nums">{value}</p>
      <p className={alert ? "mt-1 text-xs text-destructive" : "mt-1 text-xs text-muted-foreground"}>{note}</p>
    </>
  );
  return href ? (
    <Link href={href} className="rounded-lg border border-border p-4 hover:bg-muted/40">
      {body}
    </Link>
  ) : (
    <div className="rounded-lg border border-border p-4">{body}</div>
  );
}

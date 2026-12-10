import type { Metadata } from "next";
import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { formatCardDate } from "@/lib/events";
import { serverApi } from "@/lib/server-api";
import { ticketStatusLabel, ticketTone, type TicketView } from "@/lib/tickets";

export const metadata: Metadata = { title: "My tickets" };
export const instant = false;

export default async function MyTicketsPage() {
  const r = await serverApi<{ tickets: TicketView[] }>("/api/tickets");
  const tickets = r.ok ? r.data.tickets : [];
  const upcoming = tickets.filter((t) => !t.past);
  const past = tickets.filter((t) => t.past);
  return (
    <div>
      <p className="text-mono-label uppercase text-muted-foreground">Account</p>
      <h1 className="mt-1 text-3xl">My tickets</h1>
      {!r.ok ? <p className="mt-6 text-muted-foreground">Tickets couldn&apos;t be loaded. Reload to try again.</p> : null}
      {r.ok && tickets.length === 0 ? (
        <p className="mt-6 text-muted-foreground">
          No tickets yet.{" "}
          <Link href="/events" className="underline underline-offset-4">
            Find an event
          </Link>
        </p>
      ) : null}
      <TicketList title="Upcoming" tickets={upcoming} />
      <TicketList title="Past" tickets={past} muted />
    </div>
  );
}

function TicketList({ title, tickets, muted }: { title: string; tickets: TicketView[]; muted?: boolean }) {
  if (tickets.length === 0) return null;
  return (
    <section className="mt-8">
      <h2 className="text-mono-label uppercase text-muted-foreground">{title}</h2>
      <ul className="mt-3 divide-y divide-border rounded-lg border border-border">
        {tickets.map((t) => {
          const d = t.event ? formatCardDate(t.event.startsAt, t.event.timezone) : null;
          const eventGone = !t.event || t.event.removed || t.event.status === "cancelled";
          return (
            <li key={t.ticketNo}>
              <Link href={`/my/tickets/${t.ticketNo}`} className={`flex items-center gap-4 p-4 hover:bg-muted/50 ${muted ? "opacity-75" : ""}`}>
                {d ? (
                  <div className="w-12 shrink-0 text-center">
                    <p className="text-mono-label text-kumo-brand">{d.month}</p>
                    <p className="text-2xl leading-none">{d.day}</p>
                  </div>
                ) : null}
                <div className="min-w-0 flex-1">
                  <p className="truncate font-medium">{t.event?.title ?? "Event"}</p>
                  <p className="text-mono-label mt-1 truncate text-muted-foreground">
                    {t.attendeeName} · {t.ticketNo}
                  </p>
                </div>
                <Badge variant={eventGone && t.status !== "cancelled" ? "destructive" : ticketTone(t.status)}>
                  {eventGone && t.status !== "cancelled" ? "Event cancelled" : ticketStatusLabel[t.status]}
                </Badge>
              </Link>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

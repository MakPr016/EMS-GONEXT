import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { Badge } from "@/components/ui/badge";
import { buttonVariants } from "@/components/ui/button";
import { formatWhen } from "@/lib/events";
import { serverApi } from "@/lib/server-api";
import { ticketStatusLabel, ticketTone, type TicketView } from "@/lib/tickets";

export const metadata: Metadata = { title: "Ticket", robots: { index: false } };
export const instant = false;

export default async function TicketPage({ params }: PageProps<"/my/tickets/[ticketNo]">) {
  const { ticketNo } = await params;
  const r = await serverApi<{ ticket: TicketView }>(`/api/tickets/${encodeURIComponent(ticketNo)}`);
  if (!r.ok) {
    if (r.status === 404) notFound();
    return <p className="text-muted-foreground">This ticket couldn&apos;t be loaded ({r.code}). Reload to try again.</p>;
  }
  const t = r.data.ticket;
  const ev = t.event;
  return (
    <div>
      <Link href="/my/tickets" className="text-mono-label text-muted-foreground hover:text-foreground">
        ← My tickets
      </Link>
      <div className="mt-4 overflow-hidden rounded-xl border border-border">
        <div className="border-b border-border bg-cream px-6 py-5">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant={ticketTone(t.status)}>{ticketStatusLabel[t.status]}</Badge>
            {ev && (ev.removed || ev.status === "cancelled") ? <Badge variant="destructive">Event cancelled</Badge> : null}
          </div>
          <h1 className="mt-3 text-3xl leading-tight">
            {ev && !ev.removed ? (
              <Link href={`/events/${ev.slug}`} className="hover:underline">
                {ev.title}
              </Link>
            ) : (
              (ev?.title ?? "Event")
            )}
          </h1>
          {ev ? <p className="mt-1 text-sm text-muted-foreground">{formatWhen(ev.startsAt, ev.endsAt, ev.timezone)}</p> : null}
          {ev?.venue ? (
            <p className="mt-1 text-sm text-muted-foreground">
              {ev.venue.name}
              {ev.venue.address ? `, ${ev.venue.address}` : ""}
            </p>
          ) : null}
        </div>

        <div className="flex flex-col items-center px-6 py-8 text-center">
          {t.usable ? (
            <>
              {/* eslint-disable-next-line @next/next/no-img-element */}
              <img
                src={`/api/tickets/${t.ticketNo}/qr?size=512`}
                alt={`Entry QR code for ${t.attendeeName}`}
                width={256}
                height={256}
                className="size-64 rounded-md bg-white p-2 [image-rendering:pixelated]"
              />
              <p className="mt-5 text-2xl">{t.attendeeName}</p>
              <p className="text-mono-label mt-1 text-muted-foreground">{t.ticketNo}</p>
              {t.status === "checked_in" && t.checkedInAt ? (
                <p className="mt-4 rounded-md bg-muted px-3 py-2 text-sm">
                  Checked in {new Date(t.checkedInAt).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short" })}
                </p>
              ) : (
                <p className="mt-4 max-w-sm text-sm text-muted-foreground">
                  Show this code at the entrance, on your phone or printed. It admits one person and can be scanned once.
                </p>
              )}
              <a href={`/api/tickets/${t.ticketNo}/pdf`} className={`${buttonVariants({ variant: "outline" })} mt-6`} download>
                Download PDF
              </a>
            </>
          ) : (
            <>
              <p className="text-2xl">{t.attendeeName}</p>
              <p className="text-mono-label mt-1 text-muted-foreground">{t.ticketNo}</p>
              <p className="mt-4 max-w-sm text-sm text-muted-foreground">
                {t.status === "cancelled"
                  ? "This ticket was cancelled and can't be used for entry."
                  : "This event was cancelled, so the ticket can't be used for entry."}{" "}
                See{" "}
                <Link href={`/orders/${t.orderNo}`} className="underline underline-offset-4">
                  your order
                </Link>{" "}
                for refund details.
              </p>
            </>
          )}
        </div>

        {ev?.onlineUrl ? (
          <div className="border-t border-border px-6 py-4 text-sm">
            Join online:{" "}
            <a href={ev.onlineUrl} target="_blank" rel="noopener noreferrer" className="break-all text-kumo-brand underline underline-offset-4">
              {ev.onlineUrl}
            </a>
          </div>
        ) : null}
        <div className="border-t border-border px-6 py-3 text-mono-label text-muted-foreground">
          Order{" "}
          <Link href={`/orders/${t.orderNo}`} className="underline underline-offset-4">
            {t.orderNo}
          </Link>
        </div>
      </div>
    </div>
  );
}

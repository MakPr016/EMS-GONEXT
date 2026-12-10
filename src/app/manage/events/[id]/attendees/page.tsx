import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { serverApi } from "@/lib/server-api";
import { cancelSourceLabel, ticketStatusLabel, ticketTone, type AttendeeList } from "@/lib/tickets";
import { cn } from "@/lib/utils";
import { getManagedEvent } from "../../_components/data";
import { UndoCheckin } from "./undo-checkin";
import { VoidTicket } from "./void-ticket";

export const metadata: Metadata = { title: "Attendees" };
export const instant = false;

const filters = [
  { key: "", label: "All" },
  { key: "valid", label: "Not arrived" },
  { key: "checked_in", label: "Checked in" },
  { key: "cancelled", label: "Cancelled" },
];

export default async function AttendeesPage({ params, searchParams }: PageProps<"/manage/events/[id]/attendees">) {
  const { id } = await params;
  const sp = await searchParams;
  const status = typeof sp.status === "string" && filters.some((f) => f.key === sp.status) ? sp.status : "";
  const q = typeof sp.q === "string" ? sp.q.slice(0, 100) : "";
  const qs = new URLSearchParams();
  if (status) qs.set("status", status);
  if (q) qs.set("q", q);
  const [ev, r] = await Promise.all([
    getManagedEvent(id),
    serverApi<AttendeeList>(`/api/manage/events/${id}/attendees${qs.size ? `?${qs}` : ""}`),
  ]);
  if (!ev.ok) notFound();
  const e = ev.data.event;
  const canAdmin = (e.role === "admin" || e.role === "superadmin") && !e.deletedAt && e.status === "published";
  if (!r.ok) {
    if (r.status === 404) notFound();
    return <p className="text-muted-foreground">Attendees couldn&apos;t be loaded ({r.code}).</p>;
  }
  const { tickets, counts, truncated } = r.data;
  const admitted = counts.valid + counts.checkedIn;
  const href = (s: string) => {
    const p = new URLSearchParams();
    if (s) p.set("status", s);
    if (q) p.set("q", q);
    return `/manage/events/${id}/attendees${p.size ? `?${p}` : ""}`;
  };
  return (
    <div className="max-w-4xl">
      <div className="grid gap-3 sm:grid-cols-3">
        <Stat label="Checked in" value={`${counts.checkedIn} / ${admitted}`} />
        <Stat label="Not arrived" value={String(counts.valid)} />
        <Stat label="Cancelled" value={String(counts.cancelled)} />
      </div>
      <div className="mt-6 flex flex-wrap items-center justify-between gap-3">
        <nav className="flex flex-wrap gap-2" aria-label="Filter attendees">
          {filters.map((f) => (
            <Link
              key={f.key}
              href={href(f.key)}
              aria-current={status === f.key ? "page" : undefined}
              className={cn(
                "rounded-4xl border px-3 py-1 text-sm",
                status === f.key ? "border-kumo-brand bg-kumo-brand/10 text-foreground" : "border-border text-muted-foreground hover:text-foreground",
              )}
            >
              {f.label}
            </Link>
          ))}
        </nav>
        {canAdmin && counts.valid > 0 ? (
          <a href={`/api/manage/events/${id}/tickets/pdf`} className="text-sm underline underline-offset-4" download>
            Print all unused tickets (PDF)
          </a>
        ) : null}
        <form className="flex gap-2" action={`/manage/events/${id}/attendees`}>
          {status ? <input type="hidden" name="status" value={status} /> : null}
          <Input name="q" defaultValue={q} placeholder="Name, ticket or order no." aria-label="Search attendees" className="w-60" />
          <Button type="submit" variant="outline">
            Search
          </Button>
        </form>
      </div>
      {tickets.length === 0 ? (
        <p className="mt-6 text-muted-foreground">{q || status ? "No attendees match." : "No tickets yet."}</p>
      ) : (
        <div className="mt-4 overflow-x-auto rounded-lg border border-border">
          <table className="w-full text-sm">
            <thead className="bg-muted/50 text-left text-mono-label text-muted-foreground">
              <tr>
                <th className="px-4 py-2 font-normal">Attendee</th>
                <th className="px-4 py-2 font-normal">Ticket</th>
                <th className="px-4 py-2 font-normal">Status</th>
                <th className="px-4 py-2 font-normal" />
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {tickets.map((t) => (
                <tr key={t.ticketNo}>
                  <td className="px-4 py-3">
                    <p className="font-medium">{t.attendeeName}</p>
                    {t.buyerEmail ? <p className="text-xs text-muted-foreground">{t.buyerEmail}</p> : null}
                  </td>
                  <td className="px-4 py-3">
                    <p className="text-mono-label">{t.ticketNo}</p>
                    <p className="text-xs text-muted-foreground">{t.orderNo}</p>
                  </td>
                  <td className="px-4 py-3">
                    <Badge variant={ticketTone(t.status)}>{ticketStatusLabel[t.status]}</Badge>
                    {t.status === "checked_in" && t.checkedInAt ? (
                      <p className="mt-1 text-xs text-muted-foreground">
                        {new Date(t.checkedInAt).toLocaleTimeString("en-IN", { hour: "numeric", minute: "2-digit" })}
                        {t.checkedInBy ? ` by ${t.checkedInBy}` : ""}
                      </p>
                    ) : null}
                    {t.status === "cancelled" && t.cancelSource ? (
                      <p className="mt-1 text-xs text-muted-foreground">{cancelSourceLabel[t.cancelSource]}</p>
                    ) : null}
                  </td>
                  <td className="px-4 py-3 text-right whitespace-nowrap">
                    {t.status === "checked_in" ? <UndoCheckin eventId={id} ticketNo={t.ticketNo} name={t.attendeeName} /> : null}
                    {canAdmin && t.status === "valid" ? (
                      <a
                        href={`/api/manage/events/${id}/tickets/pdf?ticketNo=${t.ticketNo}`}
                        className="px-2 text-sm text-muted-foreground underline underline-offset-4 hover:text-foreground"
                        download
                      >
                        PDF
                      </a>
                    ) : null}
                    {canAdmin && t.status !== "cancelled" ? <VoidTicket eventId={id} ticketNo={t.ticketNo} name={t.attendeeName} /> : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {truncated ? <p className="mt-3 text-sm text-muted-foreground">Showing the first 2,000. Search to narrow the list.</p> : null}
    </div>
  );
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border border-border p-4">
      <p className="text-mono-label text-muted-foreground">{label}</p>
      <p className="mt-1 text-2xl">{value}</p>
    </div>
  );
}

import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { serverApi } from "@/lib/server-api";
import type { TicketCounts } from "@/lib/tickets";
import { getManagedEvent } from "../../_components/data";
import { Scanner } from "./scanner";

export const metadata: Metadata = { title: "Check-in" };
export const instant = false;

// The only page allowed to use the camera (Permissions-Policy in next.config.ts).
export default async function CheckinPage({ params }: PageProps<"/manage/events/[id]/checkin">) {
  const { id } = await params;
  const [ev, r] = await Promise.all([
    getManagedEvent(id),
    serverApi<{ counts: TicketCounts }>(`/api/manage/events/${id}/attendees?only=counts`),
  ]);
  if (!ev.ok || !r.ok) notFound();
  const e = ev.data.event;
  if (e.deletedAt || e.status !== "published") {
    return (
      <p className="text-muted-foreground">
        Check-in is open only for published events. {e.status === "draft" ? "Publish this event first." : ""}
      </p>
    );
  }
  return <Scanner eventId={id} initialCounts={r.data.counts} />;
}

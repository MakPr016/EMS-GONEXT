import Link from "next/link";
import { notFound } from "next/navigation";
import { Badge } from "@/components/ui/badge";
import { formatWhen, roleLabel, statusLabel } from "@/lib/events";
import { getManagedEvent } from "../_components/data";
import { EventActions } from "../_components/event-actions";
import { EventTabs } from "../_components/event-tabs";

export const instant = false;

export default async function ManagedEventLayout({ children, params }: LayoutProps<"/manage/events/[id]">) {
  const { id } = await params;
  const r = await getManagedEvent(id);
  if (!r.ok) {
    if (r.status === 404) notFound();
    return <p className="text-muted-foreground">This event couldn&apos;t be loaded ({r.code}).</p>;
  }
  const e = r.data.event;
  const publicPage = !e.deletedAt && e.status !== "draft";
  return (
    <div>
      <Link href={e.deletedAt ? "/manage?tab=deleted" : "/manage"} className="text-mono-label text-muted-foreground hover:text-foreground">
        ← All events
      </Link>
      <div className="mt-3 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant={e.deletedAt ? "destructive" : e.status === "published" ? "default" : e.status === "cancelled" ? "destructive" : "secondary"}>
              {e.deletedAt ? "Deleted" : statusLabel[e.status]}
            </Badge>
            <span className="text-mono-label text-muted-foreground">You: {roleLabel[e.role]}</span>
          </div>
          <h1 className="mt-2 text-2xl leading-tight md:text-3xl">{e.title}</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            {formatWhen(e.startsAt, e.endsAt, e.timezone)}
            {publicPage ? (
              <>
                {" · "}
                <Link href={`/events/${e.slug}`} className="underline underline-offset-4" target="_blank">
                  View public page
                </Link>
              </>
            ) : null}
          </p>
        </div>
        <EventActions event={e} />
      </div>
      {e.deletedAt ? (
        <div role="status" className="mt-4 rounded-md border border-destructive/30 bg-destructive/5 px-4 py-3 text-sm text-destructive">
          Deleted {new Date(e.deletedAt).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short" })}
          {e.deleteReason ? <>: {e.deleteReason}</> : null}. This event is read-only.
        </div>
      ) : e.status === "cancelled" ? (
        <div role="status" className="mt-4 rounded-md border border-border bg-cream px-4 py-3 text-sm">
          Cancelled{e.cancelReason ? <>: {e.cancelReason}</> : null}. Cancelled events are read-only.
        </div>
      ) : null}
      <EventTabs id={e.id} />
      <div className="mt-6">{children}</div>
    </div>
  );
}

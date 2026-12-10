import type { Metadata } from "next";
import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { buttonVariants } from "@/components/ui/button";
import { formatCardDate, roleLabel, statusLabel, type ManageListItem } from "@/lib/events";
import { serverApi } from "@/lib/server-api";
import { cn } from "@/lib/utils";

export const metadata: Metadata = { title: "Manage" };
export const instant = false;

export default async function ManageHome({ searchParams }: PageProps<"/manage">) {
  const sp = await searchParams;
  const deleted = sp.tab === "deleted";
  const r = await serverApi<{ events: ManageListItem[]; canCreate: boolean }>(`/api/manage/events?scope=${deleted ? "deleted" : "active"}`);
  if (!r.ok) {
    return <p className="text-muted-foreground">Events couldn&apos;t be loaded ({r.code}). Reload to try again.</p>;
  }
  const { events, canCreate } = r.data;
  return (
    <div>
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <p className="text-mono-label uppercase text-muted-foreground">{deleted ? "Deleted" : "Dashboard"}</p>
          <h1 className="mt-1 text-3xl">{deleted ? "Deleted events" : "Events you manage"}</h1>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Link href="/manage/stats" className={buttonVariants({ variant: "ghost" })}>
            Stats
          </Link>
          {events.some((e) => e.role === "admin" || e.role === "superadmin") ? (
            <Link href="/manage/refunds" className={buttonVariants({ variant: "ghost" })}>
              Refunds
            </Link>
          ) : null}
          {events.some((e) => e.role === "admin" || e.role === "superadmin") ? (
            <a href="/api/manage/export" className={buttonVariants({ variant: "outline" })} download>
              Export all
            </a>
          ) : null}
          {canCreate && !deleted ? (
            <Link href="/manage/events/new" className={buttonVariants()}>
              New event
            </Link>
          ) : null}
        </div>
      </div>
      <div className="mt-6 flex gap-1 border-b border-border">
        <Tab href="/manage" active={!deleted}>
          Active
        </Tab>
        <Tab href="/manage?tab=deleted" active={deleted}>
          Deleted
        </Tab>
      </div>
      {events.length === 0 ? (
        <div className="mt-8 rounded-lg border border-border p-6 text-muted-foreground">
          {deleted
            ? "No deleted events. Deleted events stay here, read-only, with their full history."
            : canCreate
              ? "You don't manage any events yet. Create your first one."
              : "Events where you're an admin or coordinator will appear here. Ask an event's admin to add you to its team."}
        </div>
      ) : (
        <ul className="mt-6 divide-y divide-border rounded-lg border border-border">
          {events.map((e) => (
            <EventRow key={e.id} e={e} />
          ))}
        </ul>
      )}
    </div>
  );
}

function Tab({ href, active, children }: { href: string; active: boolean; children: React.ReactNode }) {
  return (
    <Link
      href={href}
      aria-current={active ? "page" : undefined}
      className={cn("-mb-px border-b-2 px-3 py-2 text-sm font-medium", active ? "border-kumo-brand text-foreground" : "border-transparent text-muted-foreground hover:text-foreground")}
    >
      {children}
    </Link>
  );
}

function EventRow({ e }: { e: ManageListItem }) {
  const d = formatCardDate(e.startsAt, e.timezone);
  return (
    <li>
      <Link href={`/manage/events/${e.id}`} className="flex items-center gap-4 p-4 hover:bg-muted/50">
        <div className="hidden aspect-video w-28 shrink-0 overflow-hidden rounded-md bg-cream sm:block">
          {e.cover ? (
            // eslint-disable-next-line @next/next/no-img-element
            <img src={e.cover.md} alt="" width={800} height={450} loading="lazy" className="size-full object-cover" />
          ) : (
            <div className="flex size-full items-center justify-center bg-canvas-brand text-lg font-medium text-kumo-brand">{d.day}</div>
          )}
        </div>
        <div className="min-w-0 flex-1">
          <p className="truncate font-medium">{e.title}</p>
          <p className="text-mono-label mt-1 text-muted-foreground">
            {d.day} {d.month} · {d.line}
          </p>
        </div>
        <div className="flex shrink-0 flex-col items-end gap-1">
          <Badge variant={e.status === "published" ? "default" : e.status === "cancelled" ? "destructive" : "secondary"}>
            {e.deletedAt ? "Deleted" : statusLabel[e.status]}
          </Badge>
          <span className="text-mono-label text-muted-foreground">
            {roleLabel[e.role]} · {e.soldCount}/{e.capacity}
          </span>
        </div>
      </Link>
    </li>
  );
}

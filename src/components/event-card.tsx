import Link from "next/link";
import { formatCardDate, formatPrice, type PublicEvent } from "@/lib/events";

export function EventCard({ event }: { event: PublicEvent }) {
  const d = formatCardDate(event.startsAt, event.timezone);
  return (
    <Link
      href={`/events/${event.slug}`}
      className="group flex h-full flex-col overflow-hidden rounded-lg border border-border bg-card transition-[transform,border-color,box-shadow] duration-500 ease-[cubic-bezier(.16,1,.3,1)] hover:-translate-y-1 hover:border-kumo-brand hover:shadow-[0_18px_40px_-24px_rgb(38_38_38/0.45)] focus-visible:-translate-y-1"
    >
      <div className="relative aspect-video w-full overflow-hidden bg-cream">
        {event.cover ? (
          // eslint-disable-next-line @next/next/no-img-element
          <img src={event.cover.md} alt="" width={800} height={450} loading="lazy" className="size-full object-cover transition-transform duration-700 ease-[cubic-bezier(.16,1,.3,1)] group-hover:scale-[1.04]" />
        ) : (
          <div className="flex size-full items-center justify-center bg-canvas-brand transition-transform duration-700 ease-[cubic-bezier(.16,1,.3,1)] group-hover:scale-[1.04]">
            <span className="text-3xl font-medium tracking-tight text-kumo-brand">{d.day}</span>
          </div>
        )}
      </div>
      <div className="flex flex-1 gap-4 p-4">
        <div className="flex w-12 shrink-0 flex-col items-center rounded-md border border-border py-1">
          <span className="text-mono-label text-kumo-brand">{d.month}</span>
          <span className="text-xl font-medium leading-none">{d.day}</span>
        </div>
        <div className="min-w-0 flex-1">
          <h3 className="truncate text-lg group-hover:text-kumo-brand">{event.title}</h3>
          <p className="text-mono-label mt-1 text-muted-foreground">{d.line}</p>
          <p className="mt-1 truncate text-sm text-muted-foreground">
            {event.venue ? event.venue.name : event.online ? "Online" : ""} · {formatPrice(event.pricePaise)}
          </p>
        </div>
      </div>
    </Link>
  );
}

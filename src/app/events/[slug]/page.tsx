import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { connection } from "next/server";
import { Suspense } from "react";
import { MarkdownView } from "@/components/markdown";
import { Badge } from "@/components/ui/badge";
import { formatPrice, formatWhen } from "@/lib/events";
import { getAvailability, getPublicEvent } from "@/lib/public-events";
import { GetTickets } from "./get-tickets";

// The event is loaded at request time (from the 60-second runtime cache) before anything is
// sent, so an unknown, draft or deleted event gets a real 404 rather than a streamed one.
export const instant = false;

async function load(params: PageProps<"/events/[slug]">["params"]) {
  const { slug } = await params;
  await connection();
  const r = await getPublicEvent(slug);
  return r.ok ? r.event : null;
}

export async function generateMetadata({ params }: PageProps<"/events/[slug]">): Promise<Metadata> {
  const event = await load(params);
  if (!event) return { title: "Event not found" };
  const base = process.env.APP_URL ?? "http://localhost:3000";
  const url = new URL(`/events/${event.slug}`, base).toString();
  const description = event.summary || `${formatWhen(event.startsAt, event.endsAt, event.timezone)}${event.venue ? ` · ${event.venue.name}` : ""}`;
  const image = event.cover ? new URL(event.cover.og, base).toString() : undefined;
  return {
    title: event.title,
    description,
    alternates: { canonical: url },
    openGraph: {
      type: "website",
      url,
      title: event.title,
      description,
      images: image ? [{ url: image, width: 1200, height: 630 }] : undefined,
    },
    twitter: { card: image ? "summary_large_image" : "summary", title: event.title, description, images: image ? [image] : undefined },
  };
}

export default async function EventPage({ params }: PageProps<"/events/[slug]">) {
  const event = await load(params);
  if (!event) notFound();
  const cancelled = event.status === "cancelled";
  return (
    <main className="mx-auto w-full max-w-5xl flex-1 px-6 py-10">
      <Link href="/events" className="group mb-6 inline-flex items-center gap-2 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground">
        <span aria-hidden className="transition-transform duration-500 group-hover:-translate-x-1">
          ←
        </span>
        All events
      </Link>
      {cancelled ? (
        <div role="status" className="mb-6 rounded-md border border-destructive/30 bg-destructive/5 px-4 py-3 text-sm text-destructive">
          <strong className="font-medium">This event has been cancelled.</strong>
          {event.cancelReason ? <> {event.cancelReason}</> : null}
        </div>
      ) : null}
      {event.cover ? (
        // eslint-disable-next-line @next/next/no-img-element
        <img
          src={event.cover.lg}
          alt=""
          width={1600}
          height={900}
          className="aspect-video w-full rounded-lg border border-border object-cover"
          fetchPriority="high"
        />
      ) : null}
      <div className="mt-8 grid gap-10 md:grid-cols-[minmax(0,1fr)_300px]">
        <article className="min-w-0">
          <h1 className="text-3xl leading-tight md:text-4xl">{event.title}</h1>
          {event.summary ? <p className="mt-3 text-lg text-muted-foreground">{event.summary}</p> : null}
          <dl className="mt-6 space-y-4 border-y border-border py-6">
            <div>
              <dt className="text-mono-label uppercase text-muted-foreground">When</dt>
              <dd className="mt-1">{formatWhen(event.startsAt, event.endsAt, event.timezone)}</dd>
            </div>
            {event.venue ? (
              <div>
                <dt className="text-mono-label uppercase text-muted-foreground">Where</dt>
                <dd className="mt-1">
                  <span className="font-medium">{event.venue.name}</span>
                  {event.venue.address ? <span className="block text-muted-foreground">{event.venue.address}</span> : null}
                  {event.venue.mapUrl ? (
                    <a href={event.venue.mapUrl} target="_blank" rel="noopener noreferrer nofollow" className="mt-1 inline-block text-sm text-kumo-brand underline underline-offset-4">
                      Open map
                    </a>
                  ) : null}
                </dd>
              </div>
            ) : null}
            {event.online ? (
              <div>
                <dt className="text-mono-label uppercase text-muted-foreground">Online</dt>
                <dd className="mt-1 text-muted-foreground">The joining link is shared with ticket holders.</dd>
              </div>
            ) : null}
          </dl>
          {event.descriptionMd ? <MarkdownView source={event.descriptionMd} className="mt-8" /> : null}
        </article>
        <aside>
          <div className="sticky top-24 rounded-lg border border-border p-5">
            <p className="text-mono-label uppercase text-muted-foreground">Ticket</p>
            <p className="mt-1 text-3xl font-medium">{formatPrice(event.pricePaise)}</p>
            <Suspense fallback={<p className="mt-4 h-10 animate-pulse rounded bg-muted" aria-hidden />}>
              <AvailabilityPanel slug={event.slug} eventId={event.id} />
            </Suspense>
          </div>
        </aside>
      </div>
    </main>
  );
}

async function AvailabilityPanel({ slug, eventId }: { slug: string; eventId: string }) {
  const a = await getAvailability(slug);
  if (!a) return null;
  let state: { label: string; tone: "default" | "secondary" | "destructive" };
  if (a.status === "cancelled") state = { label: "Cancelled", tone: "destructive" };
  else if (a.ended) state = { label: "Event has ended", tone: "secondary" };
  else if (a.soldOut) state = { label: "Sold out", tone: "destructive" };
  else if (a.opensAt) state = { label: `Registration opens ${new Date(a.opensAt).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short" })}`, tone: "secondary" };
  else if (!a.registrationOpen) state = { label: "Registration closed", tone: "secondary" };
  else state = { label: a.seatsLeft <= 20 ? `Only ${a.seatsLeft} left` : "Tickets available", tone: "default" };
  return (
    <div className="mt-4 space-y-4">
      <Badge variant={state.tone}>{state.label}</Badge>
      {a.registrationOpen ? (
        <GetTickets eventId={eventId} slug={slug} pricePaise={a.pricePaise} maxPerOrder={a.maxPerOrder} seatsLeft={a.seatsLeft} />
      ) : null}
    </div>
  );
}

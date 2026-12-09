import Link from "next/link";
import { connection } from "next/server";
import { Suspense } from "react";
import { EventCard } from "@/components/event-card";
import { buttonVariants } from "@/components/ui/button";
import { getUpcomingEvents } from "@/lib/public-events";

export default function Home() {
  return (
    <main className="flex flex-1 flex-col">
      <section className="bg-canvas-brand px-6 py-24">
        <div className="mx-auto flex max-w-3xl flex-col items-center gap-8 text-center">
          <p className="text-mono-label uppercase tracking-wide text-cream/80">Events, simply</p>
          <h1 className="text-5xl leading-none md:text-[56px]">Find what&apos;s happening. Host what&apos;s next.</h1>
          <p className="max-w-xl text-lg text-cream/90">
            Discover events, get your ticket in seconds, and walk in with a QR code.
          </p>
          <Link href="#upcoming" className={buttonVariants({ size: "lg", className: "h-[46px] bg-cream px-6 text-ink hover:bg-kumo-brand-hover hover:text-cream" })}>
            Browse events
          </Link>
        </div>
      </section>
      <section id="upcoming" className="mx-auto w-full max-w-6xl px-6 py-16">
        <p className="text-mono-label uppercase text-muted-foreground">Coming up</p>
        <h2 className="mt-2 text-4xl">Upcoming events</h2>
        <Suspense fallback={<GridSkeleton />}>
          <UpcomingEvents />
        </Suspense>
      </section>
    </main>
  );
}

// Request-time only (the API is not reachable during `next build`), then served from the
// 60-second runtime cache.
async function UpcomingEvents() {
  await connection();
  let events;
  try {
    events = (await getUpcomingEvents()).events;
  } catch {
    return <p className="mt-6 text-muted-foreground">Events couldn&apos;t be loaded right now. Try again in a moment.</p>;
  }
  if (events.length === 0) {
    return <p className="mt-6 text-muted-foreground">Nothing scheduled yet. Check back soon.</p>;
  }
  return (
    <div className="mt-8 grid gap-6 sm:grid-cols-2 lg:grid-cols-3">
      {events.map((e) => (
        <EventCard key={e.id} event={e} />
      ))}
    </div>
  );
}

function GridSkeleton() {
  return (
    <div className="mt-8 grid gap-6 sm:grid-cols-2 lg:grid-cols-3" aria-hidden>
      {[0, 1, 2].map((i) => (
        <div key={i} className="overflow-hidden rounded-lg border border-border">
          <div className="aspect-video animate-pulse bg-muted" />
          <div className="space-y-2 p-4">
            <div className="h-5 w-2/3 animate-pulse rounded bg-muted" />
            <div className="h-4 w-1/2 animate-pulse rounded bg-muted" />
          </div>
        </div>
      ))}
    </div>
  );
}

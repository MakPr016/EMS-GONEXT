import type { Metadata } from "next";
import { connection } from "next/server";
import { Suspense, ViewTransition } from "react";
import { getUpcomingEvents } from "@/lib/public-events";
import { EventBrowser } from "./event-browser";

export const metadata: Metadata = {
  title: "Events",
  description: "Every upcoming event: search, filter and get your ticket.",
};

export default function EventsPage() {
  return (
    <main className="mx-auto w-full max-w-7xl flex-1 px-6 pb-24 md:px-10">
      <header className="pb-8 pt-12 md:pb-10 md:pt-16">
        <p className="reveal text-mono-label uppercase tracking-widest text-kumo-brand">Upcoming</p>
        <h1 className="mt-3 text-[clamp(2.25rem,4.5vw,3.5rem)] leading-[1.02] tracking-[-0.04em]">
          <span className="reveal-line">
            <span style={{ "--i": 0 } as React.CSSProperties}>Find your</span>
          </span>
          <span className="reveal-line">
            <span style={{ "--i": 1 } as React.CSSProperties}>
              next <em className="font-medium not-italic text-kumo-brand">thing</em>.
            </span>
          </span>
        </h1>
        <p className="reveal mt-4 max-w-xl text-base text-muted-foreground md:text-lg" style={{ "--i": 2 } as React.CSSProperties}>
          Talks, workshops, meetups and shows. Search, filter, and get your ticket in seconds.
        </p>
      </header>
      <Suspense
        fallback={
          <ViewTransition exit="page-exit" default="none">
            <GridSkeleton />
          </ViewTransition>
        }
      >
        <ViewTransition enter="page-enter" default="none">
          <Browser />
        </ViewTransition>
      </Suspense>
    </main>
  );
}

// Request-time only (the API isn't reachable during `next build`), then served from the
// 60-second runtime cache.
async function Browser() {
  await connection();
  let page;
  try {
    page = await getUpcomingEvents();
  } catch {
    return <p className="text-muted-foreground">Events couldn&apos;t be loaded right now. Try again in a moment.</p>;
  }
  if (page.events.length === 0) {
    return (
      <div className="rounded-lg border border-dashed border-border px-6 py-16 text-center">
        <p className="text-2xl font-medium tracking-tight">Nothing scheduled yet.</p>
        <p className="mt-2 text-muted-foreground">Check back soon.</p>
      </div>
    );
  }
  return <EventBrowser initial={page.events} nextCursor={page.nextCursor} />;
}

function GridSkeleton() {
  return (
    <div aria-hidden>
      <div className="h-11 max-w-md animate-pulse rounded-full bg-hairline" />
      <div className="mt-14 grid gap-6 sm:grid-cols-2 lg:grid-cols-3">
        {[0, 1, 2, 3, 4, 5].map((i) => (
          <div key={i} className="overflow-hidden rounded-lg border border-border">
            <div className="aspect-video animate-pulse bg-hairline" />
            <div className="space-y-2 p-4">
              <div className="h-5 w-2/3 animate-pulse rounded bg-hairline" />
              <div className="h-4 w-1/2 animate-pulse rounded bg-hairline" />
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

import Link from "next/link";
import { connection } from "next/server";
import { Suspense, ViewTransition } from "react";
import { EventCard } from "@/components/event-card";
import { getUpcomingEvents } from "@/lib/public-events";

const v = (i: number) => ({ "--i": i }) as React.CSSProperties;

export default function Home() {
  return (
    <main className="flex flex-1 flex-col">
      <section className="relative overflow-hidden border-b border-border bg-cream">
        <div aria-hidden className="pointer-events-none absolute -right-40 -top-40 size-[36rem] rounded-full bg-[radial-gradient(circle,rgb(255_94_31/0.10),transparent_65%)]" />
        <div className="relative mx-auto flex max-w-7xl flex-col px-6 pb-16 pt-16 md:px-10 md:pb-24 md:pt-24">
          <p className="reveal text-mono-label uppercase tracking-[0.2em] text-kumo-brand">Events, simply</p>
          <h1 className="mt-5 max-w-3xl text-[clamp(2.25rem,5vw,4rem)] leading-[1.02] tracking-[-0.04em]">
            <span className="reveal-line">
              <span style={v(0)}>Find what&apos;s</span>
            </span>
            <span className="reveal-line">
              <span style={v(1)}>happening.</span>
            </span>
            <span className="reveal-line">
              <span style={v(2)} className="text-muted-foreground">
                Host what&apos;s next.
              </span>
            </span>
          </h1>
          <div className="reveal mt-10 flex flex-col gap-6 md:flex-row md:items-end md:justify-between" style={v(4)}>
            <p className="max-w-md text-base text-muted-foreground md:text-lg">Discover events, get your ticket in seconds, and walk in with a QR code.</p>
            <div className="flex flex-wrap gap-3">
              <Link
                href="/events"
                className="group inline-flex h-11 items-center gap-3 rounded-full bg-ink px-6 text-sm font-medium text-cream transition-colors hover:bg-ink-soft"
              >
                Browse events
                <span aria-hidden className="transition-transform duration-500 group-hover:translate-x-1">
                  →
                </span>
              </Link>
              <Link href="/manage" className="inline-flex h-11 items-center rounded-full border border-border bg-background px-6 text-sm font-medium transition-colors hover:border-foreground">
                Host an event
              </Link>
            </div>
          </div>
        </div>
      </section>

      <section className="mx-auto w-full max-w-7xl px-6 py-16 md:px-10 md:py-20">
        <div className="flex items-end justify-between gap-6">
          <div>
            <p className="text-mono-label uppercase tracking-widest text-kumo-brand">Coming up</p>
            <h2 className="mt-3 text-[clamp(1.75rem,3vw,2.5rem)] leading-tight">Don&apos;t miss these</h2>
          </div>
          <Link href="/events" className="group hidden items-center gap-2 font-medium md:inline-flex">
            <span className="border-b border-transparent transition-colors group-hover:border-current">All events</span>
            <span aria-hidden className="text-kumo-brand transition-transform duration-500 group-hover:translate-x-1">
              →
            </span>
          </Link>
        </div>
        <Suspense
          fallback={
            <ViewTransition exit="page-exit" default="none">
              <GridSkeleton />
            </ViewTransition>
          }
        >
          <ViewTransition enter="page-enter" default="none">
            <Featured />
          </ViewTransition>
        </Suspense>
        <Link href="/events" className="mt-10 inline-flex h-11 items-center rounded-full border border-border px-6 font-medium md:hidden">
          See all events →
        </Link>
      </section>

      <section className="bg-[#0f0e0d] text-cream">
        <div className="mx-auto grid max-w-7xl gap-12 px-6 py-20 md:grid-cols-[1.2fr_2fr] md:px-10 md:py-28">
          <div>
            <p className="text-mono-label uppercase tracking-widest text-kumo-brand">For organisers</p>
            <h2 className="mt-3 text-[clamp(1.75rem,3vw,2.5rem)] leading-tight">Run the whole night from one place.</h2>
          </div>
          <ol className="grid gap-px overflow-hidden rounded-lg bg-white/10 sm:grid-cols-3">
            {[
              ["01", "Publish", "Write it up in Markdown, set a price or keep it free, and share one link."],
              ["02", "Sell", "Seats are held while people pay. Every order is saved before checkout opens."],
              ["03", "Check in", "Scan QR codes at the door on any phone. Invoices and exports are ready after."],
            ].map(([n, t, d]) => (
              <li key={n} className="bg-[#0f0e0d] p-6">
                <span className="font-mono text-xs text-white/40">{n}</span>
                <p className="mt-5 text-xl font-medium tracking-tight">{t}</p>
                <p className="mt-2 text-sm text-white/60">{d}</p>
              </li>
            ))}
          </ol>
        </div>
      </section>
    </main>
  );
}

// Request-time only (the API is not reachable during `next build`), then served from the
// 60-second runtime cache.
async function Featured() {
  await connection();
  let events;
  try {
    events = (await getUpcomingEvents()).events.slice(0, 3);
  } catch {
    return <p className="mt-10 text-muted-foreground">Events couldn&apos;t be loaded right now. Try again in a moment.</p>;
  }
  if (events.length === 0) {
    return <p className="mt-10 text-muted-foreground">Nothing scheduled yet. Check back soon.</p>;
  }
  return (
    <div className="mt-10 grid gap-6 sm:grid-cols-2 lg:grid-cols-3">
      {events.map((e, i) => (
        <div key={e.id} className="reveal" style={v(i)}>
          <EventCard event={e} />
        </div>
      ))}
    </div>
  );
}

function GridSkeleton() {
  return (
    <div className="mt-10 grid gap-6 sm:grid-cols-2 lg:grid-cols-3" aria-hidden>
      {[0, 1, 2].map((i) => (
        <div key={i} className="overflow-hidden rounded-lg border border-border">
          <div className="aspect-video animate-pulse bg-hairline" />
          <div className="space-y-2 p-4">
            <div className="h-5 w-2/3 animate-pulse rounded bg-hairline" />
            <div className="h-4 w-1/2 animate-pulse rounded bg-hairline" />
          </div>
        </div>
      ))}
    </div>
  );
}

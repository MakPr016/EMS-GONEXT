"use client";

import * as React from "react";
import { EventCard } from "@/components/event-card";
import { api } from "@/lib/api";
import type { PublicEvent } from "@/lib/events";

type Filter = "all" | "free" | "paid" | "venue" | "online";

const FILTERS: { id: Filter; label: string }[] = [
  { id: "all", label: "All" },
  { id: "free", label: "Free" },
  { id: "paid", label: "Paid" },
  { id: "venue", label: "In person" },
  { id: "online", label: "Online" },
];

function matches(e: PublicEvent, f: Filter, q: string) {
  if (f === "free" && e.pricePaise !== 0) return false;
  if (f === "paid" && e.pricePaise === 0) return false;
  if (f === "venue" && !e.venue) return false;
  if (f === "online" && !e.online) return false;
  if (!q) return true;
  const hay = `${e.title} ${e.summary} ${e.venue?.name ?? ""} ${e.venue?.address ?? ""}`.toLowerCase();
  return q
    .toLowerCase()
    .split(/\s+/)
    .every((w) => hay.includes(w));
}

export function EventBrowser({ initial, nextCursor }: { initial: PublicEvent[]; nextCursor?: string }) {
  const [events, setEvents] = React.useState(initial);
  const [cursor, setCursor] = React.useState(nextCursor);
  const [loading, setLoading] = React.useState(false);
  const [filter, setFilter] = React.useState<Filter>("all");
  const [query, setQuery] = React.useState("");
  const q = React.useDeferredValue(query.trim());
  const shown = events.filter((e) => matches(e, filter, q));

  async function more() {
    if (!cursor) return;
    setLoading(true);
    try {
      const r = await api<{ events: PublicEvent[]; nextCursor?: string }>(`/api/events?cursor=${encodeURIComponent(cursor)}`);
      setEvents((all) => [...all, ...r.events.filter((e) => !all.some((x) => x.id === e.id))]);
      setCursor(r.nextCursor);
    } finally {
      setLoading(false);
    }
  }

  return (
    <>
      <div className="reveal sticky top-16 z-30 -mx-6 border-b border-border bg-background/90 px-6 py-4 backdrop-blur-md md:top-20" style={{ "--i": 3 } as React.CSSProperties}>
        <div className="flex flex-col gap-4 md:flex-row md:items-center md:justify-between">
          <label className="group relative flex-1 md:max-w-md">
            <span className="sr-only">Search events</span>
            <svg aria-hidden viewBox="0 0 24 24" className="pointer-events-none absolute left-4 top-1/2 size-4 -translate-y-1/2 text-muted-foreground transition-colors group-focus-within:text-kumo-brand" fill="none" stroke="currentColor" strokeWidth="2">
              <circle cx="11" cy="11" r="7" />
              <path d="m20 20-3.5-3.5" />
            </svg>
            <input
              type="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search by name or venue"
              className="h-11 w-full rounded-full border border-border bg-background pl-11 pr-4 text-sm outline-none transition-colors placeholder:text-muted-foreground focus:border-kumo-brand"
            />
          </label>
          <div role="group" aria-label="Filter events" className="flex flex-wrap gap-2">
            {FILTERS.map((f) => (
              <button
                key={f.id}
                type="button"
                aria-pressed={filter === f.id}
                onClick={() => setFilter(f.id)}
                className={`h-9 rounded-full border px-4 text-sm font-medium transition-all duration-300 ${
                  filter === f.id ? "border-ink bg-ink text-cream" : "border-border hover:border-foreground"
                }`}
              >
                {f.label}
              </button>
            ))}
          </div>
        </div>
      </div>

      <p className="text-mono-label mt-8 uppercase tracking-widest text-muted-foreground" aria-live="polite">
        {shown.length === 1 ? "1 event" : `${shown.length} events`}
        {q ? ` matching “${q}”` : ""}
      </p>

      {shown.length === 0 ? (
        <div className="reveal mt-6 rounded-lg border border-dashed border-border px-6 py-16 text-center">
          <p className="text-2xl font-medium tracking-tight">Nothing matches that yet.</p>
          <button
            type="button"
            onClick={() => {
              setQuery("");
              setFilter("all");
            }}
            className="mt-4 text-sm font-medium text-kumo-brand underline-offset-4 hover:underline"
          >
            Clear search and filters
          </button>
        </div>
      ) : (
        <div key={filter} className="mt-6 grid gap-6 sm:grid-cols-2 lg:grid-cols-3">
          {shown.map((e, i) => (
            <div key={e.id} className="reveal" style={{ "--i": Math.min(i, 8) } as React.CSSProperties}>
              <EventCard event={e} />
            </div>
          ))}
        </div>
      )}

      {cursor ? (
        <div className="mt-12 flex justify-center">
          <button
            type="button"
            onClick={more}
            disabled={loading}
            className="h-11 rounded-full border border-border px-6 text-sm font-medium transition-colors hover:border-foreground disabled:opacity-60"
          >
            {loading ? "Loading…" : "Load more events"}
          </button>
        </div>
      ) : null}
    </>
  );
}

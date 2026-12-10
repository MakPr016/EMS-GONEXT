"use client";

import * as React from "react";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import { formatPrice, type Change, type RevisionItem } from "@/lib/events";
import { lineDiff } from "@/lib/line-diff";
import { cn } from "@/lib/utils";

export type HistoryPageData = { revisions: RevisionItem[]; before?: number; members: { userId: string; name: string }[] };

const actionLabel: Record<string, string> = {
  create: "Created the event",
  update: "Edited",
  cover: "Changed the cover image",
  publish: "Published",
  cancel: "Cancelled the event",
  delete: "Deleted the event",
  restore: "Restored the event",
  member_added: "Added a team member",
  member_role_changed: "Changed a team role",
  member_removed: "Removed a team member",
};

const fieldLabel: Record<string, string> = {
  slug: "Link",
  title: "Title",
  summary: "Summary",
  descriptionMd: "Description",
  cover: "Cover image",
  venue: "Venue",
  onlineUrl: "Online link",
  status: "Status",
  startsAt: "Starts",
  endsAt: "Ends",
  timezone: "Timezone",
  pricePaise: "Price",
  currency: "Currency",
  capacity: "Capacity",
  maxPerOrder: "Tickets per order",
  maxPerUser: "Tickets per person",
  regOpensAt: "Registration opens",
  regClosesAt: "Registration closes",
  cancelReason: "Cancellation note",
  deletedAt: "Deleted at",
  deleteReason: "Delete reason",
  member: "Team member",
};

type Names = Map<string, string>;

function show(field: string, v: unknown, tz: string, names: Names): string {
  if (v === null || v === undefined || v === "") return "—";
  if (field === "pricePaise" && typeof v === "number") return formatPrice(v);
  if (typeof v === "string" && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/.test(v)) {
    return new Date(v).toLocaleString("en-IN", { timeZone: tz, dateStyle: "medium", timeStyle: "short" });
  }
  if (field === "cover") return "image " + String(v).slice(0, 6) + "…";
  if (typeof v === "object") {
    const o = v as Record<string, unknown>;
    if (field === "member") return `${names.get(String(o.userId)) || "Unknown user"} (${o.role})`;
    if (field === "venue") return [o.name, o.address].filter(Boolean).join(", ") || "—";
    return JSON.stringify(v);
  }
  return String(v);
}

function ChangeRow({ c, tz, names }: { c: Change; tz: string; names: Names }) {
  const label = fieldLabel[c.field] ?? c.field;
  if (c.field === "descriptionMd") return <li className="text-sm">{label} changed</li>;
  const from = c.from === undefined ? null : show(c.field, c.from, tz, names);
  const to = c.to === undefined ? null : show(c.field, c.to, tz, names);
  return (
    <li className="text-sm">
      <span className="text-muted-foreground">{label}: </span>
      {from !== null && to !== null ? (
        <>
          <span className="line-through decoration-muted-foreground/60">{from}</span> → <span>{to}</span>
        </>
      ) : (
        <span>{to ?? from}</span>
      )}
    </li>
  );
}

function SnapshotDetails({ eventId, rev, tz, names }: { eventId: string; rev: RevisionItem; tz: string; names: Names }) {
  const [state, setState] = React.useState<{ snap?: Record<string, unknown>; prevDesc?: string; error?: string }>({});
  const descChanged = rev.changes.some((c) => c.field === "descriptionMd");

  React.useEffect(() => {
    let cancelled = false;
    const get = (v: number) => api<{ revision: RevisionItem }>(`/api/manage/events/${eventId}/history/${v}`).then((r) => r.revision);
    Promise.all([get(rev.version), descChanged && rev.version > 1 ? get(rev.version - 1) : Promise.resolve(null)])
      .then(([cur, prev]) => {
        if (!cancelled) setState({ snap: cur.snapshot, prevDesc: prev ? String(prev.snapshot?.descriptionMd ?? "") : "" });
      })
      .catch(() => !cancelled && setState({ error: "Couldn't load this version." }));
    return () => {
      cancelled = true;
    };
  }, [eventId, rev.version, descChanged]);

  if (state.error) return <p className="mt-3 text-sm text-destructive">{state.error}</p>;
  if (!state.snap) return <p className="mt-3 text-sm text-muted-foreground">Loading…</p>;
  const snap = state.snap;
  return (
    <div className="mt-3 grid gap-4">
      {descChanged ? (
        <div>
          <p className="text-mono-label uppercase text-muted-foreground">Description changes</p>
          <pre className="mt-2 max-h-96 overflow-auto rounded-md border border-border bg-background p-3 text-xs leading-relaxed">
            {lineDiff(state.prevDesc ?? "", String(snap.descriptionMd ?? "")).map((l, i) => (
              <div
                key={i}
                className={cn(
                  "whitespace-pre-wrap px-1",
                  l.kind === "add" && "bg-green-500/10 text-green-800 dark:text-green-300",
                  l.kind === "del" && "bg-destructive/10 text-destructive line-through",
                )}
              >
                {l.kind === "add" ? "+ " : l.kind === "del" ? "− " : "  "}
                {l.text || " "}
              </div>
            ))}
          </pre>
        </div>
      ) : null}
      <div>
        <p className="text-mono-label uppercase text-muted-foreground">Snapshot after version {rev.version}</p>
        <dl className="mt-2 grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[160px_1fr]">
          {Object.keys(fieldLabel)
            .filter((f) => f !== "member" && f !== "descriptionMd" && f in snap)
            .map((f) => (
              <React.Fragment key={f}>
                <dt className="text-muted-foreground">{fieldLabel[f]}</dt>
                <dd className="min-w-0 break-words">{show(f, snap[f], tz, names)}</dd>
              </React.Fragment>
            ))}
        </dl>
      </div>
    </div>
  );
}

export function History({ eventId, timezone, initial }: { eventId: string; timezone: string; initial: HistoryPageData }) {
  const [revs, setRevs] = React.useState(initial.revisions);
  const [before, setBefore] = React.useState(initial.before);
  const [names, setNames] = React.useState<Names>(() => new Map(initial.members.map((m) => [m.userId, m.name])));
  const [open, setOpen] = React.useState<number | null>(null);
  const [loading, setLoading] = React.useState(false);

  async function older() {
    if (!before) return;
    setLoading(true);
    try {
      const page = await api<HistoryPageData>(`/api/manage/events/${eventId}/history?before=${before}`);
      setRevs((r) => [...r, ...page.revisions]);
      setBefore(page.before);
      setNames((n) => new Map([...n, ...page.members.map((m) => [m.userId, m.name] as [string, string])]));
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="max-w-3xl">
      <p className="text-sm text-muted-foreground">Every change to this event and its team, newest first. The log is permanent and can&apos;t be edited.</p>
      <ol className="mt-6 border-l border-border">
        {revs.map((r) => (
          <li key={r.version} className="relative pb-6 pl-6">
            <span className="absolute -left-[5px] top-1.5 size-2.5 rounded-full border-2 border-background bg-kumo-brand" aria-hidden />
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <p>
                <span className="font-medium">{r.actorName || "Someone"}</span> <span className="text-muted-foreground">{(actionLabel[r.action] ?? r.action).toLowerCase()}</span>
              </p>
              <span className="text-mono-label text-muted-foreground">
                v{r.version} · {new Date(r.at).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short" })}
              </span>
            </div>
            {r.reason ? <p className="mt-1 text-sm">&ldquo;{r.reason}&rdquo;</p> : null}
            {r.changes.length > 0 && r.action !== "create" ? (
              <ul className="mt-2 space-y-1">
                {r.changes.map((c, i) => (
                  <ChangeRow key={i} c={c} tz={timezone} names={names} />
                ))}
              </ul>
            ) : null}
            <button type="button" className="mt-2 text-sm text-kumo-brand underline underline-offset-4" onClick={() => setOpen(open === r.version ? null : r.version)} aria-expanded={open === r.version}>
              {open === r.version ? "Hide details" : "View snapshot"}
            </button>
            {open === r.version ? <SnapshotDetails eventId={eventId} rev={r} tz={timezone} names={names} /> : null}
          </li>
        ))}
      </ol>
      {before ? (
        <Button variant="outline" onClick={older} disabled={loading}>
          {loading ? "Loading…" : "Load older changes"}
        </Button>
      ) : null}
    </div>
  );
}

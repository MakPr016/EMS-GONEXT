"use client";

import * as React from "react";
import { api } from "@/lib/api";
import type { Job } from "@/lib/events";

const labels: Record<string, string> = {
  notify_event_changed: "Emailing ticket holders about the change",
  cancel_event_fanout: "Cancelling tickets and notifying holders",
};

/** Shows background work for the event (plan A2.2), polling while it runs. */
export function JobsBanner({ eventId }: { eventId: string }) {
  const [jobs, setJobs] = React.useState<Job[]>([]);

  React.useEffect(() => {
    let stop = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      const r = await api<{ jobs: Job[] }>(`/api/manage/events/${eventId}/jobs`).catch(() => null);
      if (stop || !r) return;
      setJobs(r.jobs);
      if (r.jobs.some((j) => j.status === "queued" || j.status === "running")) timer = setTimeout(poll, 4000);
    }
    void poll();
    return () => {
      stop = true;
      if (timer) clearTimeout(timer);
    };
  }, [eventId]);

  const active = jobs.filter((j) => j.status === "queued" || j.status === "running" || j.status === "failed");
  if (active.length === 0) return null;
  return (
    <div className="grid gap-2">
      {active.map((j) => {
        const done = j.progress?.done ?? 0;
        const total = j.progress?.total ?? 0;
        const pct = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : 0;
        return (
          <div key={j.id} role="status" className="rounded-md border border-border bg-cream px-4 py-3 text-sm">
            <div className="flex justify-between gap-4">
              <span className="font-medium">
                {j.status === "failed" ? "Failed: " : ""}
                {labels[j.kind] ?? j.kind}
                {j.status === "queued" ? " (queued)" : "…"}
              </span>
              {total > 0 ? (
                <span className="text-mono-label text-muted-foreground">
                  {done.toLocaleString("en-IN")} / {total.toLocaleString("en-IN")}
                </span>
              ) : null}
            </div>
            {total > 0 ? (
              <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-muted">
                <div className="h-full bg-kumo-brand transition-all" style={{ width: `${pct}%` }} />
              </div>
            ) : null}
            {j.status === "failed" ? <p className="mt-1 text-destructive">An operator has been alerted.</p> : null}
          </div>
        );
      })}
    </div>
  );
}

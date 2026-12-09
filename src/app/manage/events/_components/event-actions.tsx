"use client";

import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { FormMessage } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, ApiError } from "@/lib/api";
import type { ManageEvent } from "@/lib/events";
import { TextareaField } from "./fields";

type Kind = "cancel" | "delete";

const copy: Record<Kind, { title: string; body: (e: ManageEvent) => string; confirm: string; done: string }> = {
  cancel: {
    title: "Cancel this event?",
    body: () =>
      "Sales stop immediately. Every ticket is cancelled, paid orders are flagged for refund, and ticket holders are emailed with your note. This can't be undone.",
    confirm: "Cancel event",
    done: "Event cancelled. Notifying ticket holders…",
  },
  delete: {
    title: "Delete this event?",
    body: (e) =>
      e.status === "published"
        ? "The public page goes away and its link stays reserved. Tickets are cancelled and holders are emailed. The event, its orders and its history stay available to admins (read-only), and a super-admin can restore it."
        : "The draft is removed from your list. Its history stays available to admins, and a super-admin can restore it.",
    confirm: "Delete event",
    done: "Event deleted",
  },
};

/** Publish / cancel / delete / restore, shown to those allowed to use them. */
export function EventActions({ event }: { event: ManageEvent }) {
  const router = useRouter();
  const [open, setOpen] = React.useState<Kind | null>(null);
  const [reason, setReason] = React.useState("");
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  async function run(path: string, init: { method?: string; body?: unknown }, done: string) {
    setBusy(true);
    setError("");
    try {
      await api(`/api/manage/events/${event.id}${path}`, init);
      toast.success(done);
      setOpen(null);
      setReason("");
      router.refresh();
      return true;
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : "Something went wrong. Try again.";
      if (open) setError(msg);
      else toast.error(msg);
      return false;
    } finally {
      setBusy(false);
    }
  }

  const deleted = !!event.deletedAt;
  const can = event.can;
  const buttons: React.ReactNode[] = [];
  if (!deleted && can.changeState && event.status === "draft") {
    buttons.push(
      <Button key="publish" disabled={busy} onClick={() => run("/publish", { method: "POST" }, "Published: the event is now public")}>
        Publish
      </Button>,
    );
  }
  if (!deleted && can.changeState && event.status === "published") {
    buttons.push(
      <Button key="cancel" variant="outline" disabled={busy} onClick={() => setOpen("cancel")}>
        Cancel event
      </Button>,
    );
  }
  if (!deleted && can.changeState) {
    buttons.push(
      <Button key="delete" variant="destructive" disabled={busy} onClick={() => setOpen("delete")}>
        Delete
      </Button>,
    );
  }
  if (deleted && can.restore) {
    buttons.push(
      <Button key="restore" disabled={busy} onClick={() => run("/restore", { method: "POST" }, "Event restored")}>
        Restore
      </Button>,
    );
  }
  if (buttons.length === 0) return null;

  const c = open ? copy[open] : null;
  return (
    <>
      <div className="flex flex-wrap gap-2">{buttons}</div>
      <Dialog open={open !== null} onOpenChange={(o) => (o ? null : (setOpen(null), setError("")))}>
        {c && open ? (
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{c.title}</DialogTitle>
              <DialogDescription>{c.body(event)}</DialogDescription>
            </DialogHeader>
            <form
              className="grid gap-4"
              onSubmit={(e) => {
                e.preventDefault();
                void run(open === "cancel" ? "/cancel" : "", { method: open === "cancel" ? "POST" : "DELETE", body: { reason } }, c.done);
              }}
            >
              <TextareaField
                label={open === "cancel" ? "Note to ticket holders" : "Reason (kept in the history)"}
                value={reason}
                onChange={(e) => setReason(e.target.value)}
                rows={3}
                maxLength={500}
                required
                minLength={3}
              />
              <FormMessage>{error}</FormMessage>
              <DialogFooter>
                <Button type="button" variant="ghost" onClick={() => setOpen(null)} disabled={busy}>
                  Keep event
                </Button>
                <Button type="submit" variant="destructive" disabled={busy || reason.trim().length < 3}>
                  {busy ? "Working…" : c.confirm}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        ) : null}
      </Dialog>
    </>
  );
}

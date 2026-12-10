"use client";

import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, ApiError } from "@/lib/api";

export function UndoCheckin({ eventId, ticketNo, name }: { eventId: string; ticketNo: string; name: string }) {
  const router = useRouter();
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  async function undo() {
    setBusy(true);
    try {
      await api("/api/manage/checkin/undo", { body: { eventId, ticketNo } });
      toast.success(`${name} is no longer checked in`);
      setOpen(false);
      router.refresh();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Couldn't undo the check-in. Check your connection.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
        Undo
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Undo check-in?</DialogTitle>
            <DialogDescription>
              {name}&apos;s ticket ({ticketNo}) goes back to not arrived, so it can be scanned again. Use this for a mistaken scan.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setOpen(false)} disabled={busy}>
              Keep
            </Button>
            <Button onClick={undo} disabled={busy}>
              {busy ? "Undoing…" : "Undo check-in"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

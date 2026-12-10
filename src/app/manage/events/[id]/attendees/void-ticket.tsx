"use client";

import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api } from "@/lib/api";

/** Admin void: cancels one ticket, frees its seat and flags a paid ticket for refund. */
export function VoidTicket({ eventId, ticketNo, name }: { eventId: string; ticketNo: string; name: string }) {
  const router = useRouter();
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const { fieldErrors, formError, reset, show } = useApiErrors();

  async function submit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const reason = new FormData(e.currentTarget).get("reason");
    setBusy(true);
    reset();
    try {
      await api(`/api/manage/events/${eventId}/tickets/${ticketNo}/cancel`, { body: { reason } });
      toast.success(`${name}'s ticket was cancelled and the buyer emailed`);
      setOpen(false);
      router.refresh();
    } catch (err) {
      show(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <Button
        variant="ghost"
        size="sm"
        className="text-destructive"
        onClick={() => {
          reset();
          setOpen(true);
        }}
      >
        Void
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Void {name}&apos;s ticket?</DialogTitle>
            <DialogDescription>
              Ticket {ticketNo} stops working at the door and its seat is released. If it was paid for, the order is flagged for a refund of
              this ticket. The buyer is emailed. This can&apos;t be undone.
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={submit} className="flex flex-col gap-4">
            <Field label="Reason" name="reason" required maxLength={300} autoComplete="off" error={fieldErrors.reason} />
            <FormMessage>{formError}</FormMessage>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setOpen(false)} disabled={busy}>
                Keep ticket
              </Button>
              <Button type="submit" variant="destructive" disabled={busy}>
                {busy ? "Voiding…" : "Void ticket"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

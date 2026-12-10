"use client";

import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { formatPrice } from "@/lib/events";
import { newIdempotencyKey } from "@/lib/orders";
import { cn } from "@/lib/utils";

/** Admin ticket issue: complimentary, or paid outside Cashfree at the event price. */
export function IssueTickets({ eventId, pricePaise }: { eventId: string; pricePaise: number }) {
  const router = useRouter();
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [payment, setPayment] = React.useState<"complimentary" | "offline">(pricePaise > 0 ? "offline" : "complimentary");
  const [quantity, setQuantity] = React.useState(1);
  const keyRef = React.useRef("");
  const { fieldErrors, formError, reset, show } = useApiErrors();

  function openDialog() {
    keyRef.current = newIdempotencyKey(); // one key per dialog: a double submit issues once
    reset();
    setOpen(true);
  }

  async function submit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const fd = new FormData(e.currentTarget);
    const names = String(fd.get("attendeeNames") ?? "")
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    setBusy(true);
    reset();
    try {
      const r = await api<{ order: { orderNo: string } }>(`/api/manage/events/${eventId}/orders/manual`, {
        headers: { "Idempotency-Key": keyRef.current },
        body: {
          email: fd.get("email"),
          name: fd.get("name"),
          phone: fd.get("phone"),
          quantity,
          attendeeNames: names,
          payment,
          note: fd.get("note"),
        },
      });
      toast.success(`Issued ${quantity} ticket${quantity > 1 ? "s" : ""} (${r.order.orderNo}). The buyer has been emailed.`);
      setOpen(false);
      router.refresh();
    } catch (err) {
      show(err);
    } finally {
      setBusy(false);
    }
  }

  const free = payment === "complimentary" || pricePaise === 0;
  return (
    <>
      <Button onClick={openDialog}>Issue tickets</Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-h-[90vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>Issue tickets</DialogTitle>
            <DialogDescription>
              Tickets go straight to the buyer&apos;s account (one is created if their email is new) and they get the usual confirmation email.
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={submit} className="flex flex-col gap-4">
            <Field label="Buyer email" name="email" type="email" required autoComplete="off" error={fieldErrors.email} />
            <Field label="Buyer name" name="name" required autoComplete="off" error={fieldErrors.name} />
            <Field label="Phone (optional)" name="phone" type="tel" autoComplete="off" error={fieldErrors.phone} />
            <Field
              label="Tickets"
              name="quantity"
              type="number"
              min={1}
              max={50}
              value={quantity}
              onChange={(e) => setQuantity(Math.max(1, Math.min(50, Number(e.target.value) || 1)))}
              error={fieldErrors.quantity}
            />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="issue-names">Attendee names (optional, one per line)</Label>
              <Textarea id="issue-names" name="attendeeNames" rows={3} placeholder="Defaults to the buyer's name" />
              {fieldErrors.attendeeNames ? <p className="text-sm text-destructive">{fieldErrors.attendeeNames}</p> : null}
            </div>
            <fieldset className="flex flex-col gap-2">
              <legend className="mb-1 text-sm font-medium">Payment</legend>
              {pricePaise > 0 ? (
                <Choice checked={payment === "offline"} onSelect={() => setPayment("offline")}>
                  Paid outside the site (cash, bank transfer): {formatPrice(pricePaise * quantity)}, with an invoice
                </Choice>
              ) : null}
              <Choice checked={payment === "complimentary"} onSelect={() => setPayment("complimentary")}>
                Complimentary (free, no invoice)
              </Choice>
            </fieldset>
            <Field label="Internal note (optional)" name="note" maxLength={300} autoComplete="off" error={fieldErrors.note} />
            <FormMessage>{formError}</FormMessage>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setOpen(false)} disabled={busy}>
                Cancel
              </Button>
              <Button type="submit" disabled={busy}>
                {busy ? "Issuing…" : `Issue ${quantity} ticket${quantity > 1 ? "s" : ""}${free ? "" : ` · ${formatPrice(pricePaise * quantity)}`}`}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

function Choice({ checked, onSelect, children }: { checked: boolean; onSelect: () => void; children: React.ReactNode }) {
  return (
    <label className={cn("flex cursor-pointer items-start gap-2 rounded-md border p-3 text-sm", checked ? "border-kumo-brand" : "border-border")}>
      <input type="radio" checked={checked} onChange={onSelect} className="mt-0.5" />
      <span>{children}</span>
    </label>
  );
}

/** Voids the order's invoice and issues a corrected one (numbered by the next job run). */
export function RegenerateInvoice({ orderNo }: { orderNo: string }) {
  const router = useRouter();
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const { fieldErrors, formError, reset, show } = useApiErrors();

  async function submit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const fd = new FormData(e.currentTarget);
    setBusy(true);
    reset();
    try {
      await api(`/api/manage/orders/${orderNo}/invoice`, {
        body: { reason: fd.get("reason"), buyerName: fd.get("buyerName"), buyerAddress: fd.get("buyerAddress"), buyerGstin: fd.get("buyerGstin") },
      });
      toast.success("Invoice reissued. The new number is assigned within a few minutes.");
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
        onClick={() => {
          reset();
          setOpen(true);
        }}
      >
        Reissue
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Reissue invoice</DialogTitle>
            <DialogDescription>
              The current invoice is voided (it stays on record) and a corrected one gets a new number in the current financial year. Leave
              fields empty to keep them.
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={submit} className="flex flex-col gap-4">
            <Field label="Reason" name="reason" required maxLength={300} autoComplete="off" error={fieldErrors.reason} />
            <Field label="Buyer name" name="buyerName" autoComplete="off" error={fieldErrors.buyerName} />
            <Field label="Buyer address" name="buyerAddress" autoComplete="off" error={fieldErrors.buyerAddress} />
            <Field label="Buyer GSTIN" name="buyerGstin" autoComplete="off" placeholder="29ABCDE1234F1Z5" error={fieldErrors.buyerGstin} />
            <FormMessage>{formError}</FormMessage>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setOpen(false)} disabled={busy}>
                Cancel
              </Button>
              <Button type="submit" disabled={busy}>
                {busy ? "Reissuing…" : "Void and reissue"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { FormMessage } from "@/components/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { api, ApiError } from "@/lib/api";
import { formatPrice, formatWhen } from "@/lib/events";
import { orderStatusLabel, refundReasonLabel, statusTone, type DocRef, type OrderView } from "@/lib/orders";

declare global {
  interface Window {
    Cashfree?: (opts: { mode: "sandbox" | "production" }) => {
      checkout: (o: { paymentSessionId: string; redirectTarget?: string }) => Promise<{ error?: { message?: string } }>;
    };
  }
}

const SDK = "https://sdk.cashfree.com/js/v3/cashfree.js";

function loadCashfree(): Promise<NonNullable<Window["Cashfree"]>> {
  if (window.Cashfree) return Promise.resolve(window.Cashfree);
  return new Promise((resolve, reject) => {
    const s = document.createElement("script");
    s.src = SDK;
    s.async = true;
    s.onload = () => (window.Cashfree ? resolve(window.Cashfree) : reject(new Error("Cashfree SDK unavailable")));
    s.onerror = () => reject(new Error("Couldn't load the payment page. Check your connection and try again."));
    document.head.appendChild(s);
  });
}

function useCountdown(until?: string) {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    if (!until) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [until]);
  if (!until) return null;
  const ms = new Date(until).getTime() - now;
  if (ms <= 0) return "0:00";
  const m = Math.floor(ms / 60000);
  const s = Math.floor((ms % 60000) / 1000);
  return `${m}:${String(s).padStart(2, "0")}`;
}

export function OrderDetail({ initial, autoPay }: { initial: OrderView; autoPay: boolean }) {
  const router = useRouter();
  const [order, setOrder] = React.useState(initial);
  const [busy, setBusy] = React.useState<string | null>(null);
  const [error, setError] = React.useState("");
  const autoPayDone = React.useRef(false);
  const open = order.status === "created" || order.status === "pending";
  const left = useCountdown(open ? order.holdExpiresAt : undefined);

  // Poll while the order is unsettled (the server checks Cashfree at most every 10 s).
  React.useEffect(() => {
    if (!open) return;
    let stop = false;
    const t = setInterval(async () => {
      const r = await api<{ order: OrderView }>(`/api/orders/${order.orderNo}`).catch(() => null);
      if (!stop && r) setOrder(r.order);
    }, 4000);
    return () => {
      stop = true;
      clearInterval(t);
    };
  }, [open, order.orderNo]);

  const pay = React.useCallback(async () => {
    if (!order.paymentSessionId || order.paymentMode === "mock") return;
    setError("");
    setBusy("pay");
    try {
      const cf = (await loadCashfree())({ mode: order.paymentMode === "production" ? "production" : "sandbox" });
      const r = await cf.checkout({ paymentSessionId: order.paymentSessionId, redirectTarget: "_self" });
      if (r?.error?.message) setError(r.error.message);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't open the payment page.");
    } finally {
      setBusy(null);
    }
  }, [order.paymentSessionId, order.paymentMode]);

  React.useEffect(() => {
    if (autoPay && !autoPayDone.current && order.status === "pending" && order.paymentMode !== "mock") {
      autoPayDone.current = true;
      void pay();
    }
  }, [autoPay, order.status, order.paymentMode, pay]);

  async function act(path: string, body: unknown, label: string, done?: string) {
    setError("");
    setBusy(label);
    try {
      const r = await api<{ order: OrderView }>(`/api/${path}`, { body });
      setOrder(r.order);
      if (done) toast.success(done);
      router.refresh();
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Something went wrong. Try again.");
    } finally {
      setBusy(null);
    }
  }

  const ev = order.event;
  return (
    <div className="grid gap-6">
      <div>
        <p className="text-mono-label uppercase text-muted-foreground">Order {order.orderNo}</p>
        <div className="mt-2 flex flex-wrap items-center gap-3">
          <h1 className="text-3xl leading-tight md:text-4xl">{ev ? ev.title : "Event"}</h1>
          <Badge variant={statusTone(order.status)}>{orderStatusLabel[order.status]}</Badge>
        </div>
        {ev ? (
          <p className="mt-1 text-sm text-muted-foreground">
            {formatWhen(ev.startsAt, ev.endsAt, ev.timezone)}
            {ev.venue ? ` · ${ev.venue.name}` : ""}
            {ev.removed ? " · This event has been removed" : ev.status === "cancelled" ? " · This event has been cancelled" : ""}
          </p>
        ) : null}
      </div>

      {order.maintenance ? (
        <FormMessage tone="info">We&apos;re doing maintenance. Your order is safe; its status will update shortly.</FormMessage>
      ) : null}

      {open ? (
        <section className="rounded-lg border border-border p-5">
          {order.status === "created" ? (
            <p>Setting up your payment…</p>
          ) : (
            <>
              <p className="text-lg">
                {formatPrice(order.amountPaise)} for {order.quantity} ticket{order.quantity > 1 ? "s" : ""}
              </p>
              <p className="mt-1 text-sm text-muted-foreground">
                Your seats are held{left ? <> for another <span className="font-medium text-foreground">{left}</span></> : null}.
              </p>
              {order.lastAttempt ? (
                <p role="alert" className="mt-3 rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">
                  {order.lastAttempt.status === "USER_DROPPED" ? "The payment wasn't completed." : "Payment failed."}
                  {order.lastAttempt.message ? ` ${order.lastAttempt.message}.` : ""} You can try again.
                </p>
              ) : null}
              {order.paymentMode === "mock" ? (
                <div className="mt-4 rounded-md border border-dashed border-kumo-brand p-4">
                  <p className="text-mono-label uppercase text-kumo-brand">Test mode · simulated payment gateway</p>
                  <p className="mt-1 text-sm text-muted-foreground">No money moves. Choose how this payment attempt ends:</p>
                  <div className="mt-3 flex flex-wrap gap-2">
                    <Button disabled={!!busy} onClick={() => act(`payments/mock/${order.orderNo}`, { outcome: "SUCCESS" }, "mock", "Payment received")}>
                      Pay successfully
                    </Button>
                    <Button variant="outline" disabled={!!busy} onClick={() => act(`payments/mock/${order.orderNo}`, { outcome: "FAILED" }, "mock")}>
                      Fail the payment
                    </Button>
                    <Button variant="ghost" disabled={!!busy} onClick={() => act(`payments/mock/${order.orderNo}`, { outcome: "USER_DROPPED" }, "mock")}>
                      Close without paying
                    </Button>
                  </div>
                </div>
              ) : (
                <Button className="mt-4 h-10" disabled={!!busy || !order.paymentSessionId} onClick={pay}>
                  {busy === "pay" ? "Opening payment…" : order.lastAttempt ? "Try paying again" : "Pay now"}
                </Button>
              )}
            </>
          )}
          <div className="mt-4 flex flex-wrap gap-3 text-sm">
            <button
              type="button"
              className="text-muted-foreground underline underline-offset-4 hover:text-foreground"
              disabled={!!busy}
              onClick={() => act(`orders/${order.orderNo}/verify`, {}, "verify")}
            >
              {busy === "verify" ? "Checking…" : "I've paid: check again"}
            </button>
            <button
              type="button"
              className="text-destructive underline underline-offset-4"
              disabled={!!busy}
              onClick={() => {
                if (window.confirm("Cancel this order and release the seats?")) void act(`orders/${order.orderNo}/cancel`, {}, "cancel", "Order cancelled");
              }}
            >
              Cancel order
            </button>
          </div>
          <FormMessage>{error}</FormMessage>
        </section>
      ) : null}

      {order.status === "paid" ? (
        <section className="rounded-lg border border-border p-5">
          <h2 className="text-xl">You&apos;re going</h2>
          <p className="mt-1 text-sm text-muted-foreground">
            {order.quantity} ticket{order.quantity > 1 ? "s" : ""} · {formatPrice(order.amountPaise)} · confirmation sent by email
          </p>
          {ev?.onlineUrl ? (
            <p className="mt-3 text-sm">
              Join online:{" "}
              <a href={ev.onlineUrl} target="_blank" rel="noopener noreferrer" className="break-all text-kumo-brand underline underline-offset-4">
                {ev.onlineUrl}
              </a>
            </p>
          ) : null}
          <ul className="mt-4 divide-y divide-border rounded-md border border-border">
            {order.tickets.map((t) => (
              <li key={t.ticketNo}>
                <Link href={`/my/tickets/${t.ticketNo}`} className="flex items-center justify-between gap-3 px-4 py-3 hover:bg-muted/50">
                  <div>
                    <p className="font-medium">{t.attendeeName}</p>
                    <p className="text-mono-label text-muted-foreground">{t.ticketNo}</p>
                  </div>
                  <span className="flex items-center gap-3">
                    <Badge variant={t.status === "cancelled" ? "destructive" : "secondary"}>
                      {t.status === "valid" ? "Valid" : t.status === "checked_in" ? "Checked in" : "Cancelled"}
                    </Badge>
                    {t.status !== "cancelled" ? <span className="text-sm text-kumo-brand">QR code →</span> : null}
                  </span>
                </Link>
              </li>
            ))}
          </ul>
          <p className="mt-3 text-mono-label text-muted-foreground">Open a ticket for its QR code. Each person shows their own at the entrance.</p>
          {order.needsRefund && order.refundReason === "ticket_voided" ? (
            <p className="mt-3 rounded-md bg-muted px-3 py-2 text-sm">
              The organiser cancelled {order.tickets.filter((t) => t.status === "cancelled").length > 1 ? "some tickets" : "a ticket"} on this
              order. A refund for {order.tickets.filter((t) => t.status === "cancelled").length > 1 ? "them" : "it"} has been flagged and is
              processed by the organiser.
            </p>
          ) : null}
          <DocumentLink kind="invoice" orderNo={order.orderNo} doc={order.invoice} />
        </section>
      ) : null}

      {order.status === "paid_needs_refund" ? (
        <section className="rounded-lg border border-destructive/30 bg-destructive/5 p-5">
          <h2 className="text-xl">Payment received, refund due</h2>
          <p className="mt-2 text-sm">
            We received {formatPrice(order.amountPaise)}, but couldn&apos;t issue tickets because{" "}
            {refundReasonLabel[order.refundReason ?? ""] ?? "the order couldn't be fulfilled"}. Your payment has been flagged for a full
            refund, which the organiser processes.
          </p>
          <DocumentLink kind="receipt" orderNo={order.orderNo} doc={order.receipt} />
        </section>
      ) : null}

      {order.status === "cancelled" || order.status === "expired" || order.status === "failed" ? (
        <section className="rounded-lg border border-border p-5">
          <p>
            {order.status === "cancelled"
              ? "This order was cancelled and its seats were released."
              : order.status === "expired"
                ? "This order expired before payment was completed. The seats were released."
                : "This order couldn't be completed."}{" "}
            No payment was taken.
          </p>
          {ev && !ev.removed ? (
            <Link href={`/events/${ev.slug}`} className="mt-3 inline-block text-sm text-kumo-brand underline underline-offset-4">
              Back to the event
            </Link>
          ) : null}
        </section>
      ) : null}
    </div>
  );
}

// Invoices and receipts are numbered by a background job a few minutes after payment.
function DocumentLink({ kind, orderNo, doc }: { kind: "invoice" | "receipt"; orderNo: string; doc?: DocRef }) {
  if (!doc) return null;
  const label = kind === "invoice" ? "invoice" : "receipt";
  if (doc.status !== "issued") {
    return (
      <p className="mt-3 text-sm text-muted-foreground">
        Your {label} is being generated. It&apos;ll be ready here in a few minutes{kind === "invoice" ? ", and we'll email you" : ""}.
      </p>
    );
  }
  return (
    <p className="mt-3 text-sm">
      <a href={`/api/orders/${orderNo}/${kind}`} className="text-kumo-brand underline underline-offset-4" download>
        Download {label} {doc.number}
      </a>
    </p>
  );
}

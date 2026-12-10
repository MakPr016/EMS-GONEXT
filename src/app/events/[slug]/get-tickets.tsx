"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import * as React from "react";
import { Field, FormMessage } from "@/components/form";
import { Button } from "@/components/ui/button";
import { useTurnstile } from "@/components/turnstile";
import { api, ApiError, hasSessionHint, type User } from "@/lib/api";
import { formatPrice } from "@/lib/events";
import { newIdempotencyKey, type OrderView } from "@/lib/orders";

const noop = () => () => {};

type Props = { eventId: string; slug: string; pricePaise: number; maxPerOrder: number; seatsLeft: number };

/** Ticket request form on the public event page (signed-in buyers). */
export function GetTickets({ eventId, slug, pricePaise, maxPerOrder, seatsLeft }: Props) {
  const router = useRouter();
  const human = useTurnstile();
  // The sign-in hint cookie is only readable in the browser; null while server-rendering.
  const hint = React.useSyncExternalStore(noop, hasSessionHint, () => null);
  const [meFailed, setMeFailed] = React.useState(false);
  const signedIn = hint === null ? null : hint && !meFailed;
  const [user, setUser] = React.useState<User | null>(null);
  const [open, setOpen] = React.useState(false);
  const [qty, setQty] = React.useState(1);
  const [names, setNames] = React.useState<string[]>([""]);
  const [phone, setPhone] = React.useState("");
  const [pending, setPending] = React.useState(false);
  const [error, setError] = React.useState<React.ReactNode>("");
  const [fieldErr, setFieldErr] = React.useState<Record<string, string>>({});
  // One key per attempt: a double click or a retried request can't create a second order.
  const keyRef = React.useRef<string>("");

  async function start() {
    setOpen(true);
    if (user) return;
    try {
      const r = await api<{ user: User }>("/api/auth/me");
      setUser(r.user);
      setNames((n) => n.map((x, i) => (i === 0 && !x ? r.user.name : x)));
      setPhone(r.user.phone ?? "");
    } catch {
      setMeFailed(true);
      setOpen(false);
    }
  }

  function setQuantity(q: number) {
    setQty(q);
    setNames((n) => Array.from({ length: q }, (_, i) => n[i] ?? ""));
    keyRef.current = "";
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    setFieldErr({});
    if (!keyRef.current) keyRef.current = newIdempotencyKey();
    setPending(true);
    try {
      const r = await api<{ order: OrderView }>("/api/orders", {
        body: { eventId, quantity: qty, attendeeNames: names, phone },
        headers: { "Idempotency-Key": keyRef.current, ...human.headers },
      });
      router.push(`/orders/${r.order.orderNo}${r.order.status === "pending" ? "?pay=1" : ""}`);
    } catch (err) {
      setPending(false);
      keyRef.current = "";
      human.reset();
      if (!(err instanceof ApiError)) return setError("Something went wrong. Check your connection and try again.");
      if (err.code === "hold_exists" && err.field) {
        return setError(
          <>
            You already have an unpaid order for this event.{" "}
            <Link className="underline underline-offset-4" href={`/orders/${err.field}`}>
              Continue with it
            </Link>
          </>,
        );
      }
      if (err.code === "email_unverified") {
        return setError(
          <>
            {err.message}.{" "}
            <Link className="underline underline-offset-4" href="/my/account">
              Account settings
            </Link>
          </>,
        );
      }
      if (err.field) setFieldErr({ [err.field]: err.message });
      else setError(err.message);
    }
  }

  if (signedIn === null) return null;
  if (!signedIn) {
    return (
      <Link href={`/login?next=${encodeURIComponent(`/events/${slug}`)}`} className="flex h-10 w-full items-center justify-center rounded-4xl bg-primary text-sm font-medium text-primary-foreground hover:bg-primary/80">
        Sign in to get tickets
      </Link>
    );
  }
  if (!open) {
    return (
      <Button className="h-10 w-full" onClick={start}>
        {pricePaise === 0 ? "Register" : "Get tickets"}
      </Button>
    );
  }
  const max = Math.max(1, Math.min(maxPerOrder, seatsLeft));
  return (
    <form onSubmit={submit} className="grid gap-3" noValidate>
      <label className="grid gap-1.5 text-sm font-medium">
        Tickets
        <select
          value={qty}
          onChange={(e) => setQuantity(Number(e.target.value))}
          className="h-9 rounded-3xl border border-input bg-background px-3 text-sm"
        >
          {Array.from({ length: max }, (_, i) => i + 1).map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </select>
      </label>
      {names.map((n, i) => (
        <Field
          key={i}
          label={qty === 1 ? "Attendee name" : `Attendee ${i + 1}`}
          name={`attendee-${i}`}
          value={n}
          onChange={(e) => setNames((all) => all.map((x, j) => (j === i ? e.target.value : x)))}
          maxLength={200}
          error={i === 0 ? fieldErr.attendeeNames : undefined}
        />
      ))}
      {pricePaise > 0 ? (
        <Field label="Mobile number" name="phone" type="tel" autoComplete="tel" value={phone} onChange={(e) => setPhone(e.target.value)} error={fieldErr.phone} hint="Needed by the payment provider" />
      ) : null}
      {fieldErr.quantity ? <p className="text-sm text-destructive">{fieldErr.quantity}</p> : null}
      <FormMessage>{error}</FormMessage>
      {human.widget}
      <Button type="submit" className="h-10" disabled={pending || !human.ready}>
        {pending ? "Reserving…" : pricePaise === 0 ? "Confirm registration" : `Continue to pay ${formatPrice(pricePaise * qty)}`}
      </Button>
      <p className="text-mono-label text-muted-foreground">
        {pricePaise === 0 ? "Free. Your tickets are issued straight away." : "Seats are held for 15 minutes while you pay."}
      </p>
    </form>
  );
}

// Order types (mirroring internal/orders JSON) and display helpers.

import type { Venue } from "@/lib/events";

export type OrderStatus = "created" | "pending" | "paid" | "failed" | "cancelled" | "expired" | "paid_needs_refund";

export type OrderView = {
  orderNo: string;
  status: OrderStatus;
  quantity: number;
  unitPricePaise: number;
  amountPaise: number;
  currency: string;
  attendeeNames: string[];
  createdAt: string;
  paidAt?: string;
  holdExpiresAt?: string;
  needsRefund: boolean;
  refundReason?: string;
  cancelReason?: string;
  paymentMode: "mock" | "sandbox" | "production";
  paymentSessionId?: string;
  lastAttempt?: { status: string; at: string; message?: string };
  event: {
    id: string;
    slug: string;
    title: string;
    startsAt: string;
    endsAt: string;
    timezone: string;
    venue: Venue | null;
    onlineUrl?: string;
    status: string;
    removed: boolean;
  } | null;
  tickets: { ticketNo: string; attendeeName: string; status: "valid" | "checked_in" | "cancelled" }[];
  invoice?: DocRef;
  receipt?: DocRef;
  maintenance?: boolean;
};

/** An invoice or receipt: numbered ("issued") or still waiting for its number. */
export type DocRef = { status: "pending_number" | "issued"; number?: string };

export type MyOrder = {
  orderNo: string;
  status: OrderStatus;
  quantity: number;
  amountPaise: number;
  needsRefund: boolean;
  createdAt: string;
  eventTitle: string;
  eventSlug: string;
  startsAt: string;
  timezone: string;
};

export type ManageOrder = {
  orderNo: string;
  status: OrderStatus;
  buyerName: string;
  buyerEmail: string;
  quantity: number;
  amountPaise: number;
  source: "web" | "admin" | "recovered";
  needsRefund: boolean;
  refundReason?: string;
  createdAt: string;
  paidAt?: string;
  invoice?: DocRef;
};

export const orderStatusLabel: Record<OrderStatus, string> = {
  created: "Starting payment",
  pending: "Awaiting payment",
  paid: "Confirmed",
  failed: "Failed",
  cancelled: "Cancelled",
  expired: "Expired",
  paid_needs_refund: "Refund due",
};

export const refundReasonLabel: Record<string, string> = {
  event_cancelled: "the event was cancelled",
  event_deleted: "the event was removed",
  late_payment_no_capacity: "the event sold out before the payment completed",
  event_missing_after_restore: "the event is no longer available",
  account_deleted: "the account was deleted",
  ticket_voided: "a ticket was voided",
};

export function statusTone(s: OrderStatus): "default" | "secondary" | "destructive" {
  if (s === "paid") return "default";
  if (s === "paid_needs_refund" || s === "failed") return "destructive";
  return "secondary";
}

export function newIdempotencyKey(): string {
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

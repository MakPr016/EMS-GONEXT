import type { EventStatus, Venue } from "@/lib/events";

// Mirrors internal/tickets views.

export type TicketStatus = "valid" | "checked_in" | "cancelled";

export type TicketView = {
  ticketNo: string;
  orderNo: string;
  attendeeName: string;
  status: TicketStatus;
  checkedInAt?: string;
  usable: boolean;
  past: boolean;
  event: {
    id: string;
    slug: string;
    title: string;
    startsAt: string;
    endsAt: string;
    timezone: string;
    venue: Venue | null;
    onlineUrl?: string;
    status: EventStatus;
    removed: boolean;
  } | null;
};

export type TeamTicket = {
  ticketNo: string;
  orderNo: string;
  attendeeName: string;
  status: TicketStatus;
  checkedInAt?: string;
  checkedInBy?: string;
  cancelledAt?: string;
  cancelSource?: "admin_void" | "event_fanout" | "account_deleted";
  buyerEmail?: string;
};

export type TicketCounts = { valid: number; checkedIn: number; cancelled: number };

export type CheckinOutcome = "checked_in" | "already_checked_in" | "cancelled" | "wrong_event" | "invalid" | "undone";

export type CheckinResult = { result: CheckinOutcome; ticket?: TeamTicket; counts: TicketCounts };

export type AttendeeList = { tickets: TeamTicket[]; counts: TicketCounts; truncated: boolean };

export const ticketStatusLabel: Record<TicketStatus, string> = {
  valid: "Valid",
  checked_in: "Checked in",
  cancelled: "Cancelled",
};

export const cancelSourceLabel: Record<string, string> = {
  admin_void: "voided by the organiser",
  event_fanout: "the event was cancelled",
  account_deleted: "the account was deleted",
};

export function ticketTone(s: TicketStatus): "default" | "secondary" | "destructive" {
  return s === "valid" ? "default" : s === "checked_in" ? "secondary" : "destructive";
}

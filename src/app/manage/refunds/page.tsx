import type { Metadata } from "next";
import Link from "next/link";
import { formatPrice } from "@/lib/events";
import { orderStatusLabel, refundReasonLabel, type OrderStatus } from "@/lib/orders";
import { serverApi } from "@/lib/server-api";
import type { RefundRow } from "@/lib/stats";

export const metadata: Metadata = { title: "Refunds due" };
export const instant = false;

export default async function RefundsPage() {
  const r = await serverApi<{ refunds: RefundRow[]; totalDuePaise: number }>("/api/manage/refunds");
  if (!r.ok) return <p className="text-muted-foreground">Refunds couldn&apos;t be loaded ({r.code}).</p>;
  const { refunds, totalDuePaise } = r.data;
  return (
    <div>
      <Link href="/manage" className="text-mono-label text-muted-foreground hover:text-foreground">
        ← All events
      </Link>
      <h1 className="mt-3 text-4xl">Refunds due</h1>
      <p className="mt-2 max-w-2xl text-sm text-muted-foreground">
        Orders that owe money back, on events you administer. Refunds are made by hand in the Cashfree dashboard (or in cash for
        offline payments) using the payment reference; the flag stays on the order as the record.
      </p>
      {refunds.length === 0 ? (
        <p className="mt-8 text-muted-foreground">Nothing to refund.</p>
      ) : (
        <>
          <p className="mt-6 text-2xl font-semibold tabular-nums">
            {formatPrice(totalDuePaise)} <span className="text-base font-normal text-muted-foreground">across {refunds.length} orders</span>
          </p>
          <div className="mt-4 overflow-x-auto rounded-lg border border-border">
            <table className="w-full text-sm">
              <thead className="bg-muted/40 text-left text-mono-label text-muted-foreground">
                <tr>
                  <th className="px-4 py-2 font-normal">Buyer</th>
                  <th className="px-4 py-2 font-normal">Event</th>
                  <th className="px-4 py-2 font-normal">Why</th>
                  <th className="px-4 py-2 font-normal">Payment</th>
                  <th className="px-4 py-2 text-right font-normal">Due</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {refunds.map((o) => (
                  <tr key={o.orderNo}>
                    <td className="px-4 py-3">
                      <p className="font-medium">{o.buyerName}</p>
                      <p className="text-xs text-muted-foreground">{o.buyerEmail}</p>
                      <p className="text-mono-label text-muted-foreground">{o.orderNo}</p>
                    </td>
                    <td className="px-4 py-3">
                      <Link href={`/manage/events/${o.eventId}/orders?status=refund`} className="hover:underline">
                        {o.eventTitle}
                      </Link>
                    </td>
                    <td className="px-4 py-3">
                      {refundReasonLabel[o.refundReason] ?? o.refundReason}
                      <p className="text-xs text-muted-foreground">{orderStatusLabel[o.status as OrderStatus] ?? o.status}</p>
                    </td>
                    <td className="px-4 py-3">
                      <p className="text-mono-label">{o.paymentId || (o.source === "admin" ? "offline" : "—")}</p>
                      {o.paidAt ? (
                        <p className="text-xs text-muted-foreground">{new Date(o.paidAt).toLocaleDateString("en-IN", { dateStyle: "medium" })}</p>
                      ) : null}
                    </td>
                    <td className="px-4 py-3 text-right tabular-nums">
                      {formatPrice(o.duePaise)}
                      {o.duePaise !== o.amountPaise ? <p className="text-xs text-muted-foreground">of {formatPrice(o.amountPaise)}</p> : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </div>
  );
}

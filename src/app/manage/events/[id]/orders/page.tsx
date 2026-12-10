import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { Badge } from "@/components/ui/badge";
import { formatPrice } from "@/lib/events";
import { orderStatusLabel, refundReasonLabel, statusTone, type ManageOrder } from "@/lib/orders";
import { serverApi } from "@/lib/server-api";
import { cn } from "@/lib/utils";
import { getManagedEvent } from "../../_components/data";

export const metadata: Metadata = { title: "Orders" };
export const instant = false;

const filters = [
  { key: "", label: "All" },
  { key: "paid", label: "Confirmed" },
  { key: "pending", label: "Awaiting payment" },
  { key: "refund", label: "Refund due" },
];

export default async function EventOrdersPage({ params, searchParams }: PageProps<"/manage/events/[id]/orders">) {
  const { id } = await params;
  const sp = await searchParams;
  const status = typeof sp.status === "string" && filters.some((f) => f.key === sp.status) ? sp.status : "";
  const [ev, r] = await Promise.all([
    getManagedEvent(id),
    serverApi<{ orders: ManageOrder[] }>(`/api/manage/events/${id}/orders${status ? `?status=${status}` : ""}`),
  ]);
  if (!ev.ok || !r.ok) notFound();
  const e = ev.data.event;
  const orders = r.data.orders;
  return (
    <div className="max-w-4xl">
      <div className="grid gap-3 sm:grid-cols-3">
        <Stat label="Sold" value={`${e.soldCount} / ${e.capacity}`} />
        <Stat label="Held by unpaid orders" value={String(e.reservedCount)} />
        <Stat label="Price" value={formatPrice(e.pricePaise)} />
      </div>
      <nav className="mt-6 flex flex-wrap gap-2" aria-label="Filter orders">
        {filters.map((f) => (
          <Link
            key={f.key}
            href={`/manage/events/${id}/orders${f.key ? `?status=${f.key}` : ""}`}
            aria-current={status === f.key ? "page" : undefined}
            className={cn(
              "rounded-4xl border px-3 py-1 text-sm",
              status === f.key ? "border-kumo-brand bg-kumo-brand/10 text-foreground" : "border-border text-muted-foreground hover:text-foreground",
            )}
          >
            {f.label}
          </Link>
        ))}
      </nav>
      {orders.length === 0 ? (
        <p className="mt-6 text-muted-foreground">No orders{status ? " in this view" : " yet"}.</p>
      ) : (
        <div className="mt-4 overflow-x-auto rounded-lg border border-border">
          <table className="w-full text-sm">
            <thead className="border-b border-border bg-muted/40 text-left">
              <tr>
                <th className="px-3 py-2 font-medium">Buyer</th>
                <th className="px-3 py-2 font-medium">Tickets</th>
                <th className="px-3 py-2 font-medium">Amount</th>
                <th className="px-3 py-2 font-medium">Status</th>
                <th className="px-3 py-2 font-medium">Placed</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {orders.map((o) => (
                <tr key={o.orderNo}>
                  <td className="px-3 py-2">
                    <p className="font-medium">{o.buyerName}</p>
                    <p className="text-muted-foreground">{o.buyerEmail}</p>
                    <p className="text-mono-label text-muted-foreground">
                      {o.orderNo}
                      {o.source !== "web" ? ` · ${o.source}` : ""}
                    </p>
                  </td>
                  <td className="px-3 py-2">{o.quantity}</td>
                  <td className="px-3 py-2">{formatPrice(o.amountPaise)}</td>
                  <td className="px-3 py-2">
                    <Badge variant={statusTone(o.status)}>{orderStatusLabel[o.status]}</Badge>
                    {o.needsRefund ? (
                      <p className="mt-1 text-xs text-destructive">Refund: {refundReasonLabel[o.refundReason ?? ""] ?? o.refundReason}</p>
                    ) : null}
                  </td>
                  <td className="px-3 py-2 text-muted-foreground">
                    {new Date(o.createdAt).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short" })}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <p className="mt-3 text-mono-label text-muted-foreground">Refunds are processed manually with Cashfree; the flag stays on the order.</p>
    </div>
  );
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border border-border p-4">
      <p className="text-mono-label uppercase text-muted-foreground">{label}</p>
      <p className="mt-1 text-2xl font-medium">{value}</p>
    </div>
  );
}

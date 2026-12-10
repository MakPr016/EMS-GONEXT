import type { Metadata } from "next";
import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { formatCardDate, formatPrice } from "@/lib/events";
import { orderStatusLabel, statusTone, type MyOrder } from "@/lib/orders";
import { serverApi } from "@/lib/server-api";

export const metadata: Metadata = { title: "My orders" };
export const instant = false;

export default async function MyOrdersPage() {
  const r = await serverApi<{ orders: MyOrder[] }>("/api/orders");
  const orders = r.ok ? r.data.orders : [];
  return (
    <div>
      <p className="text-mono-label uppercase text-muted-foreground">Account</p>
      <h1 className="mt-1 text-3xl">My orders</h1>
      {!r.ok ? <p className="mt-6 text-muted-foreground">Orders couldn&apos;t be loaded. Reload to try again.</p> : null}
      {r.ok && orders.length === 0 ? (
        <p className="mt-6 text-muted-foreground">
          No orders yet.{" "}
          <Link href="/events" className="underline underline-offset-4">
            Find an event
          </Link>
        </p>
      ) : null}
      {orders.length > 0 ? (
        <ul className="mt-6 divide-y divide-border rounded-lg border border-border">
          {orders.map((o) => {
            const d = o.timezone ? formatCardDate(o.startsAt, o.timezone) : null;
            return (
              <li key={o.orderNo}>
                <Link href={`/orders/${o.orderNo}`} className="flex items-center gap-4 p-4 hover:bg-muted/50">
                  <div className="min-w-0 flex-1">
                    <p className="truncate font-medium">{o.eventTitle || "Event"}</p>
                    <p className="text-mono-label mt-1 text-muted-foreground">
                      {d ? `${d.day} ${d.month} · ` : ""}
                      {o.quantity} ticket{o.quantity > 1 ? "s" : ""} · {formatPrice(o.amountPaise)}
                    </p>
                  </div>
                  <Badge variant={statusTone(o.status)}>{orderStatusLabel[o.status]}</Badge>
                </Link>
              </li>
            );
          })}
        </ul>
      ) : null}
    </div>
  );
}

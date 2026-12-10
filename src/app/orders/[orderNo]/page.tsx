import type { Metadata } from "next";
import { notFound } from "next/navigation";
import type { OrderView } from "@/lib/orders";
import { serverApi } from "@/lib/server-api";
import { OrderDetail } from "./order-detail";

export const instant = false;
export const metadata: Metadata = { title: "Your order", robots: { index: false } };

export default async function OrderPage({ params, searchParams }: PageProps<"/orders/[orderNo]">) {
  const { orderNo } = await params;
  const sp = await searchParams;
  if (!/^ORD_[0-9A-Z]{26}$/.test(orderNo)) notFound();
  const r = await serverApi<{ order: OrderView }>(`/api/orders/${orderNo}`);
  if (!r.ok) notFound();
  return <OrderDetail initial={r.data.order} autoPay={sp.pay === "1"} />;
}

import { requireUser } from "@/lib/require-user";

// Orders are request-time only and signed-in only; ownership is enforced by the API (a
// non-owner gets 404). Blocking, so a signed-out visitor gets a real redirect.
export const instant = false;

export default async function OrdersLayout({ children }: LayoutProps<"/orders">) {
  await requireUser("/my/orders");
  return <div className="mx-auto w-full max-w-3xl flex-1 px-6 py-10">{children}</div>;
}

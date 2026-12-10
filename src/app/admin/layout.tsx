import { notFound } from "next/navigation";
import { requireUser } from "@/lib/require-user";

// Request-time only, and blocking: the guard runs before anything streams (plan R4 §1.5a).
// This is UX only: every /api/admin route checks for a super-admin itself.
export const instant = false;

export default async function AdminLayout({ children }: LayoutProps<"/admin">) {
  const user = await requireUser("/admin/users");
  if (!user.isSuperAdmin) notFound();
  return <main className="mx-auto w-full max-w-6xl flex-1 px-6 py-12">{children}</main>;
}

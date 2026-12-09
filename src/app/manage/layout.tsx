import Link from "next/link";
import { requireUser } from "@/lib/require-user";

// Request-time only, and blocking: the guard runs before anything streams, so an unauthorised
// request gets a real 307 and no page content (plan R4 §1.5a: no static shell here).
export const instant = false;

export default async function ManageLayout({ children }: LayoutProps<"/manage">) {
  const user = await requireUser("/manage");
  const nav = [
    { href: "/manage", label: "Dashboard" },
    { href: "/manage/events", label: "Events", soon: true },
    ...(user.isSuperAdmin ? [{ href: "/admin/users", label: "Users", soon: true }] : []),
  ];
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-1 gap-8 px-6 py-10">
      <aside className="hidden w-52 shrink-0 md:block">
        <p className="text-mono-label uppercase text-muted-foreground">Manage</p>
        <nav className="mt-3 flex flex-col gap-1">
          {nav.map((n) =>
            n.soon ? (
              <span key={n.href} className="rounded-md px-3 py-1.5 text-sm text-muted-foreground/60">
                {n.label} <span className="text-mono-label">soon</span>
              </span>
            ) : (
              <Link key={n.href} href={n.href} className="rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground">
                {n.label}
              </Link>
            ),
          )}
        </nav>
      </aside>
      <section className="min-w-0 flex-1">{children}</section>
    </div>
  );
}

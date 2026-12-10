import type { Metadata } from "next";
import Link from "next/link";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { User } from "@/lib/api";
import { serverApi } from "@/lib/server-api";
import { cn } from "@/lib/utils";
import { UserTable, type AdminUser } from "./user-table";

export const metadata: Metadata = { title: "Users", robots: { index: false } };
export const instant = false;

const filters = [
  { key: "", label: "All" },
  { key: "superadmin", label: "Super-admins" },
  { key: "creators", label: "Can create events" },
  { key: "disabled", label: "Disabled" },
  { key: "stub", label: "Unclaimed" },
];

export default async function UsersPage({ searchParams }: PageProps<"/admin/users">) {
  const sp = await searchParams;
  const q = typeof sp.q === "string" ? sp.q.slice(0, 100) : "";
  const filter = typeof sp.filter === "string" && filters.some((f) => f.key === sp.filter) ? sp.filter : "";
  const cursor = typeof sp.cursor === "string" ? sp.cursor : "";
  const qs = new URLSearchParams();
  if (q) qs.set("q", q);
  if (filter) qs.set("filter", filter);
  if (cursor) qs.set("cursor", cursor);
  const [me, r] = await Promise.all([
    serverApi<{ user: User }>("/api/auth/me"),
    serverApi<{ users: AdminUser[]; nextCursor: string }>(`/api/admin/users${qs.size ? `?${qs}` : ""}`),
  ]);
  if (!me.ok || !r.ok) return <p className="text-muted-foreground">Users couldn&apos;t be loaded ({r.ok ? "me" : r.code}).</p>;
  const link = (over: Record<string, string>) => {
    const p = new URLSearchParams();
    const v = { q, filter, ...over };
    for (const [k, x] of Object.entries(v)) if (x) p.set(k, x);
    return `/admin/users${p.size ? `?${p}` : ""}`;
  };
  return (
    <div>
      <p className="text-mono-label uppercase text-muted-foreground">Admin</p>
      <h1 className="mt-1 text-3xl">Users</h1>
      <p className="mt-2 max-w-2xl text-sm text-muted-foreground">
        Promoting, demoting or disabling asks for your password again. Disabling signs the person out everywhere at once. Every
        change is recorded in the audit log.
      </p>
      <div className="mt-6 flex flex-wrap items-center justify-between gap-3">
        <nav className="flex flex-wrap gap-2" aria-label="Filter users">
          {filters.map((f) => (
            <Link
              key={f.key}
              href={link({ filter: f.key })}
              aria-current={filter === f.key ? "page" : undefined}
              className={cn(
                "rounded-4xl border px-3 py-1 text-sm",
                filter === f.key ? "border-kumo-brand bg-kumo-brand/10 text-foreground" : "border-border text-muted-foreground hover:text-foreground",
              )}
            >
              {f.label}
            </Link>
          ))}
        </nav>
        <form className="flex gap-2" action="/admin/users">
          {filter ? <input type="hidden" name="filter" value={filter} /> : null}
          <Input name="q" defaultValue={q} placeholder="Name or email" aria-label="Search users" className="w-64" />
          <Button type="submit" variant="outline">
            Search
          </Button>
        </form>
      </div>
      <UserTable users={r.data.users} me={me.data.user} />
      <div className="mt-4 flex gap-4 text-sm">
        {cursor ? (
          <Link href={link({})} className="underline underline-offset-4">
            ← First page
          </Link>
        ) : null}
        {r.data.nextCursor ? (
          <Link href={link({ cursor: r.data.nextCursor })} className="underline underline-offset-4">
            Next page →
          </Link>
        ) : null}
      </div>
    </div>
  );
}

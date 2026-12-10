"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import * as React from "react";
import { Button, buttonVariants } from "@/components/ui/button";
import { api, hasSessionHint, type User } from "@/lib/api";

export function SiteHeader() {
  const router = useRouter();
  const [user, setUser] = React.useState<User | null | undefined>(undefined);

  React.useEffect(() => {
    let cancelled = false;
    const load: Promise<User | null> = hasSessionHint()
      ? api<{ user: User }>("/api/auth/me").then((r) => r.user, () => null)
      : Promise.resolve(null);
    load.then((u) => {
      if (!cancelled) setUser(u);
    });
    return () => {
      cancelled = true;
    };
  }, []);

  async function logout() {
    await api("/api/auth/logout", { method: "POST" }).catch(() => undefined);
    setUser(null);
    router.push("/");
    router.refresh();
  }

  return (
    <header className="sticky top-0 z-40 h-16 border-b border-border bg-background">
      <nav className="mx-auto flex h-full max-w-6xl items-center justify-between px-6">
        <Link href="/" className="text-lg font-medium tracking-tight">
          gonext
        </Link>
        <div className="flex items-center gap-2">
          {user === undefined ? null : user ? (
            <>
              <Link href="/my/tickets" className="rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground">
                Tickets
              </Link>
              <Link href="/my/orders" className="rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground">
                Orders
              </Link>
              <Link href="/manage" className="rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground">
                Manage
              </Link>
              {user.isSuperAdmin ? (
                <Link href="/admin/users" className="rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground">
                  Admin
                </Link>
              ) : null}
              <Link href="/my/account" className="rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground">
                {user.name.split(" ")[0]}
              </Link>
              <Button variant="outline" size="sm" onClick={logout}>
                Sign out
              </Button>
            </>
          ) : (
            <>
              <Link href="/login" className="rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground">
                Sign in
              </Link>
              <Link href="/register" className={buttonVariants({ size: "sm" })}>
                Create account
              </Link>
            </>
          )}
        </div>
      </nav>
    </header>
  );
}

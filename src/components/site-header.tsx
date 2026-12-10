"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import * as React from "react";
import { SiteMenu, useMenu } from "@/components/site-menu";
import { api, hasSessionHint, type User } from "@/lib/api";

export function SiteHeader() {
  const router = useRouter();
  const pathname = usePathname();
  const [user, setUser] = React.useState<User | null | undefined>(undefined);
  const menu = useMenu();
  const button = React.useRef<HTMLButtonElement>(null);
  const [scrolled, setScrolled] = React.useState(false);
  const overMenu = menu.state === "open";

  // Re-read the session on navigation, so signing in or out updates the header.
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
  }, [pathname]);

  React.useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 8);
    onScroll();
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);

  async function logout() {
    await api("/api/auth/logout", { method: "POST" }).catch(() => undefined);
    setUser(null);
    router.push("/");
    router.refresh();
  }

  return (
    <>
      <header
        style={{ viewTransitionName: "site-header" }}
        className={`site-header sticky top-0 z-[60] h-16 transition-[background-color,border-color,color] duration-300 md:h-20 ${
          overMenu
            ? "border-b border-white/10 bg-transparent text-cream"
            : scrolled
              ? "border-b border-border bg-background/85 backdrop-blur-md"
              : "border-b border-transparent bg-background"
        }`}
      >
        <nav className="mx-auto flex h-full max-w-7xl items-center justify-between px-6 md:px-10">
          <Link href="/" className="group flex items-baseline gap-1.5 text-xl font-medium tracking-[-0.04em]" aria-label="gonext home">
            gonext
            <span className="inline-block size-2 rounded-full bg-kumo-brand transition-transform duration-500 group-hover:scale-150" aria-hidden />
          </Link>
          <div className="flex items-center gap-2">
            {!overMenu && user === null ? (
              <>
                <Link href="/login" className="hidden h-10 items-center rounded-full border border-border px-5 text-sm font-medium transition-colors hover:border-foreground sm:inline-flex">
                  Sign in
                </Link>
                <Link href="/register" className="inline-flex h-10 items-center rounded-full bg-ink px-5 text-sm font-medium text-cream transition-colors hover:bg-ink-soft">
                  Sign up
                </Link>
              </>
            ) : null}
            {!overMenu && user ? (
              <Link href="/my/tickets" className="hidden h-10 items-center rounded-full border border-border px-5 text-sm font-medium transition-colors hover:border-foreground sm:inline-flex">
                My tickets
              </Link>
            ) : null}
            <button
              ref={button}
              type="button"
              onClick={menu.toggle}
              aria-expanded={overMenu}
              aria-controls="site-menu"
              className={`ml-1 inline-flex h-10 items-center gap-3 rounded-full text-sm font-medium uppercase tracking-[0.14em] transition-colors ${
                overMenu ? "border border-white/20 px-5 hover:border-cream" : "px-3 hover:bg-muted"
              }`}
            >
              <span className={overMenu ? "" : "sr-only"}>{overMenu ? "Close" : "Menu"}</span>
              <span className="relative block h-3 w-7" aria-hidden>
                <span
                  className={`absolute left-0 h-0.5 w-full rounded bg-current transition-all duration-500 ease-[cubic-bezier(.7,0,.2,1)] ${overMenu ? "top-[5px] rotate-45 scale-x-75" : "top-0"}`}
                />
                <span
                  className={`absolute left-0 h-0.5 w-full rounded bg-current transition-all duration-500 ease-[cubic-bezier(.7,0,.2,1)] ${overMenu ? "top-[5px] -rotate-45 scale-x-75" : "top-[10px]"}`}
                />
              </span>
            </button>
          </div>
        </nav>
      </header>
      <SiteMenu state={menu.state} onClose={menu.close} user={user} onSignOut={logout} returnFocus={button} />
    </>
  );
}

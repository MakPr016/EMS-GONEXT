"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import * as React from "react";
import type { User } from "@/lib/api";

// Full-screen navigation. Opening draws an ink curtain down over the page, then the numbered
// links rise into place one after another. Choosing a link starts the navigation behind the
// curtain and lifts it once the new page is in, so the menu doubles as the page transition.

type Item = { href: string; label: string; note?: string };

function items(user: User | null | undefined): Item[] {
  const base: Item[] = [
    { href: "/", label: "Home" },
    { href: "/events", label: "Events", note: "What's on" },
  ];
  if (user) {
    base.push(
      { href: "/my/tickets", label: "My tickets" },
      { href: "/my/orders", label: "Orders" },
      { href: "/manage", label: "Manage", note: "Host & run events" },
    );
    if (user.isSuperAdmin) base.push({ href: "/admin/users", label: "Admin" });
    base.push({ href: "/my/account", label: "Account" });
  } else if (user === null) {
    base.push({ href: "/login", label: "Sign in" }, { href: "/register", label: "Create account" });
  }
  return base;
}

function isActive(pathname: string, href: string) {
  return href === "/" ? pathname === "/" : pathname === href || pathname.startsWith(href + "/");
}

export type MenuState = "closed" | "open" | "closing";

/** How long the closing curtain takes; keep in step with .site-menu[data-state="closing"]. */
const CLOSE_MS = 520;

export function useMenu() {
  const [state, setState] = React.useState<MenuState>("closed");
  const timer = React.useRef<ReturnType<typeof setTimeout> | null>(null);
  const close = React.useCallback(() => {
    setState((s) => (s === "open" ? "closing" : s));
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => setState("closed"), CLOSE_MS);
  }, []);
  const open = React.useCallback(() => {
    if (timer.current) clearTimeout(timer.current);
    setState("open");
  }, []);
  React.useEffect(() => () => {
    if (timer.current) clearTimeout(timer.current);
  }, []);
  return { state, open, close, toggle: state === "open" ? close : open };
}

export function SiteMenu({
  state,
  onClose,
  user,
  onSignOut,
  returnFocus,
}: {
  state: MenuState;
  onClose: () => void;
  user: User | null | undefined;
  onSignOut: () => void;
  returnFocus: React.RefObject<HTMLButtonElement | null>;
}) {
  const pathname = usePathname();
  const panel = React.useRef<HTMLDivElement>(null);
  const openedAt = React.useRef(pathname);
  const list = items(user);

  // Lift the curtain once any navigation has rendered (including a redirect elsewhere).
  React.useEffect(() => {
    if (state !== "open") {
      openedAt.current = pathname;
      return;
    }
    if (pathname !== openedAt.current) {
      openedAt.current = pathname;
      onClose();
    }
  }, [pathname, state, onClose]);

  // Lock scrolling, trap focus, close on Escape, and return focus to the menu button.
  React.useEffect(() => {
    if (state !== "open") return;
    const prev = document.documentElement.style.overflow;
    document.documentElement.style.overflow = "hidden";
    const first = panel.current?.querySelector<HTMLElement>("a[href], button");
    first?.focus({ preventScroll: true });
    const btn = returnFocus.current;
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
        return;
      }
      if (e.key !== "Tab" || !panel.current) return;
      const f = Array.from(panel.current.querySelectorAll<HTMLElement>("a[href], button:not([disabled])"));
      if (f.length === 0) return;
      const [a, z] = [f[0], f[f.length - 1]];
      if (e.shiftKey && document.activeElement === a) {
        e.preventDefault();
        z.focus();
      } else if (!e.shiftKey && document.activeElement === z) {
        e.preventDefault();
        a.focus();
      }
    }
    document.addEventListener("keydown", onKey);
    return () => {
      document.documentElement.style.overflow = prev;
      document.removeEventListener("keydown", onKey);
      btn?.focus({ preventScroll: true });
    };
  }, [state, onClose, returnFocus]);

  if (state === "closed") return null;

  return (
    <div
      ref={panel}
      id="site-menu"
      role="dialog"
      aria-modal="true"
      aria-label="Site menu"
      data-state={state}
      className="site-menu fixed inset-0 z-50 flex flex-col overflow-y-auto bg-[#0f0e0d] text-cream"
    >
      <div className="site-menu-grain pointer-events-none absolute inset-0" aria-hidden />
      <div className="relative mx-auto flex w-full max-w-7xl flex-1 flex-col px-6 pb-10 pt-24 md:px-10">
        <nav aria-label="Main">
          <ol className="border-t border-white/10">
            {list.map((it, i) => {
              const active = isActive(pathname, it.href);
              return (
                <li key={it.href} className="site-menu-row border-b border-white/10" style={{ "--i": i } as React.CSSProperties}>
                  <Link
                    href={it.href}
                    aria-current={active ? "page" : undefined}
                    onClick={(e) => {
                      if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
                      if (active) onClose();
                    }}
                    className="group grid grid-cols-[3rem_1fr_auto] items-center gap-4 overflow-hidden py-3 outline-none focus-visible:bg-white/5 md:grid-cols-[5rem_1fr_auto] md:py-3.5"
                  >
                    <span className={`site-menu-num font-mono text-xs tabular-nums transition-colors ${active ? "text-kumo-brand" : "text-white/35 group-hover:text-cream"}`}>
                      {String(i + 1).padStart(2, "0")}
                    </span>
                    <span className="site-menu-label block overflow-hidden">
                      <span className="block text-[clamp(1.75rem,4vw,3.25rem)] font-medium leading-[1.1] tracking-[-0.035em] transition-colors duration-300 group-hover:text-kumo-brand group-focus-visible:text-kumo-brand">
                        {it.label}
                      </span>
                    </span>
                    <span className="hidden items-center gap-3 md:flex">
                      {it.note ? <span className="text-mono-label uppercase tracking-widest text-white/40">{it.note}</span> : null}
                      <span
                        aria-hidden
                        className="inline-block text-2xl text-kumo-brand opacity-0 transition-opacity duration-300 group-hover:opacity-100 group-focus-visible:opacity-100"
                      >
                        ↗
                      </span>
                    </span>
                  </Link>
                </li>
              );
            })}
          </ol>
        </nav>

        <footer className="site-menu-foot mt-auto grid gap-10 border-t border-white/10 pt-8 text-sm md:grid-cols-3" style={{ "--i": list.length } as React.CSSProperties}>
          <div>
            <p className="text-xl font-medium tracking-tight">gonext</p>
            <p className="mt-1 text-white/60">Events, simply.</p>
            <p className="mt-4 max-w-xs text-white/50">Discover events, get your ticket in seconds, and walk in with a QR code.</p>
          </div>
          <div>
            <p className="text-mono-label uppercase tracking-widest text-white/40">Host</p>
            <p className="mt-3 text-white/70">Run registrations, payments, check-in and invoices in one place.</p>
            <Link href={user ? "/manage/events/new" : "/register"} className="mt-4 inline-flex items-center gap-2 rounded-full bg-cream px-5 py-2.5 font-medium text-ink transition-colors hover:bg-white">
              {user ? "Create an event" : "Start hosting"} <span aria-hidden>→</span>
            </Link>
          </div>
          <div className="md:text-right">
            <p className="text-mono-label uppercase tracking-widest text-white/40">{user ? "Signed in" : "Account"}</p>
            {user ? (
              <>
                <p className="mt-3 text-cream">{user.name}</p>
                <p className="text-white/50">{user.email}</p>
                <button type="button" onClick={onSignOut} className="mt-4 rounded-full border border-white/20 px-5 py-2.5 transition-colors hover:border-cream">
                  Sign out
                </button>
              </>
            ) : (
              <p className="mt-3 text-white/70">Sign in to see your tickets and orders.</p>
            )}
            <p className="mt-6">
              <Link href="/privacy" className="text-white/50 underline-offset-4 hover:text-cream hover:underline">
                Privacy notice
              </Link>
            </p>
          </div>
        </footer>
      </div>
    </div>
  );
}

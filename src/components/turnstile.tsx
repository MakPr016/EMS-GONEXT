"use client";

import * as React from "react";

// Cloudflare Turnstile (optional bot check). Renders nothing unless
// NEXT_PUBLIC_TURNSTILE_SITE_KEY was set at build time; the server checks tokens only when
// TURNSTILE_SECRET is set (set both or neither). Tokens are single use, so callers reset the
// widget after every submit.

const SITE_KEY = process.env.NEXT_PUBLIC_TURNSTILE_SITE_KEY ?? "";
const SCRIPT = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit";

type TurnstileAPI = {
  render: (el: HTMLElement, opts: Record<string, unknown>) => string;
  reset: (id: string) => void;
  remove: (id: string) => void;
};
declare global {
  interface Window {
    turnstile?: TurnstileAPI;
  }
}

let loading: Promise<TurnstileAPI> | null = null;
function load(): Promise<TurnstileAPI> {
  if (window.turnstile) return Promise.resolve(window.turnstile);
  loading ??= new Promise((resolve, reject) => {
    const s = document.createElement("script");
    s.src = SCRIPT;
    s.async = true;
    s.onload = () => (window.turnstile ? resolve(window.turnstile) : reject(new Error("Turnstile unavailable")));
    s.onerror = () => {
      loading = null;
      reject(new Error("Couldn't load the security check"));
    };
    document.head.appendChild(s);
  });
  return loading;
}

/** Returns the widget to render, request headers carrying the token, and a reset for after submit. */
export function useTurnstile() {
  // A callback ref: the widget's container may mount after the hook (e.g. a form opened later).
  const [el, setEl] = React.useState<HTMLDivElement | null>(null);
  const id = React.useRef<string | null>(null);
  const [token, setToken] = React.useState("");

  React.useEffect(() => {
    if (!SITE_KEY || !el) return;
    let cancelled = false;
    load()
      .then((ts) => {
        if (cancelled || id.current) return;
        id.current = ts.render(el, {
          sitekey: SITE_KEY,
          callback: (t: string) => setToken(t),
          "expired-callback": () => setToken(""),
          "error-callback": () => setToken(""),
        });
      })
      .catch(() => setToken(""));
    return () => {
      cancelled = true;
      if (id.current && window.turnstile) window.turnstile.remove(id.current);
      id.current = null;
      setToken("");
    };
  }, [el]);

  const reset = React.useCallback(() => {
    setToken("");
    if (id.current && window.turnstile) window.turnstile.reset(id.current);
  }, []);

  return {
    enabled: Boolean(SITE_KEY),
    ready: !SITE_KEY || token !== "",
    headers: (token ? { "X-Turnstile-Token": token } : {}) as Record<string, string>,
    reset,
    widget: SITE_KEY ? <div ref={setEl} className="min-h-[65px]" /> : null,
  };
}

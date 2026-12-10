"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import * as React from "react";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Button } from "@/components/ui/button";
import { useTurnstile } from "@/components/turnstile";
import { api } from "@/lib/api";

/** Reads ?token= once and removes it from the address bar (keeps it out of history/referrers). */
function useLinkToken(): string {
  const params = useSearchParams();
  const [token] = React.useState(() => params.get("token") ?? "");
  React.useEffect(() => {
    if (token && typeof window !== "undefined") window.history.replaceState(null, "", window.location.pathname);
  }, [token]);
  return token;
}

export function VerifyEmail() {
  const token = useLinkToken();
  const [state, setState] = React.useState<"working" | "ok" | "error">(token ? "working" : "error");
  const started = React.useRef(false);

  React.useEffect(() => {
    if (!token || started.current) return;
    started.current = true;
    api("/api/auth/verify-email", { body: { token }, retry: false })
      .then(() => setState("ok"))
      .catch(() => setState("error"));
  }, [token]);

  if (state === "working") return <p className="text-sm text-muted-foreground">Confirming your email…</p>;
  if (state === "ok")
    return (
      <div className="flex flex-col gap-4">
        <FormMessage tone="info">Your email is confirmed.</FormMessage>
        <Link href="/login" className="text-primary">
          Continue to sign in
        </Link>
      </div>
    );
  return <ResendVerification />;
}

function ResendVerification() {
  const [sent, setSent] = React.useState<string | null>(null);
  const { fieldErrors, formError, reset, show } = useApiErrors();
  const human = useTurnstile();
  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    try {
      const r = await api<{ message: string }>("/api/auth/resend-verification", {
        body: { email: new FormData(e.currentTarget).get("email") },
        retry: false,
        headers: human.headers,
      });
      setSent(r.message);
    } catch (err) {
      human.reset();
      show(err);
    }
  }
  return (
    <div className="flex flex-col gap-4">
      <FormMessage>This confirmation link is invalid or has expired.</FormMessage>
      {sent ? (
        <FormMessage tone="info">{sent}</FormMessage>
      ) : (
        <form onSubmit={onSubmit} className="flex flex-col gap-4" noValidate>
          <FormMessage>{formError}</FormMessage>
          <Field label="Email" name="email" type="email" autoComplete="email" required error={fieldErrors.email} />
          {human.widget}
          <Button type="submit" disabled={!human.ready}>
            Send a new link
          </Button>
        </form>
      )}
    </div>
  );
}

export function SetPassword({ mode }: { mode: "reset" | "claim" }) {
  const token = useLinkToken();
  const [busy, setBusy] = React.useState(false);
  const [done, setDone] = React.useState(false);
  const [mismatch, setMismatch] = React.useState("");
  const { fieldErrors, formError, reset, show } = useApiErrors();

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    setMismatch("");
    const f = new FormData(e.currentTarget);
    if (f.get("password") !== f.get("confirm")) {
      setMismatch("Passwords don't match");
      return;
    }
    setBusy(true);
    try {
      await api(mode === "claim" ? "/api/auth/claim" : "/api/auth/reset-password", {
        body: mode === "claim" ? { token, password: f.get("password"), name: f.get("name") } : { token, password: f.get("password") },
        retry: false,
      });
      setDone(true);
    } catch (err) {
      show(err);
    } finally {
      setBusy(false);
    }
  }

  if (!token) return <FormMessage>This link is invalid or has expired.</FormMessage>;
  if (done)
    return (
      <div className="flex flex-col gap-4">
        <FormMessage tone="info">Your password is set. All other sessions were signed out.</FormMessage>
        <Link href="/login" className="text-primary">
          Sign in
        </Link>
      </div>
    );

  return (
    <form onSubmit={onSubmit} className="flex flex-col gap-4" noValidate>
      <FormMessage>{formError}</FormMessage>
      {mode === "claim" ? <Field label="Your name" name="name" autoComplete="name" error={fieldErrors.name} hint="Optional: update how your name appears." /> : null}
      <Field label="New password" name="password" type="password" autoComplete="new-password" required error={fieldErrors.password} hint="8–72 characters." autoFocus />
      <Field label="Confirm password" name="confirm" type="password" autoComplete="new-password" required error={mismatch} />
      <Button type="submit" size="lg" disabled={busy}>
        {busy ? "Saving…" : "Set password"}
      </Button>
    </form>
  );
}

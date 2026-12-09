"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import * as React from "react";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Button } from "@/components/ui/button";
import { api, refreshSession, safeNext, type User } from "@/lib/api";

type LoginResponse = { user?: User; totpRequired?: boolean; pendingToken?: string };

export function LoginForm() {
  const router = useRouter();
  const params = useSearchParams();
  const next = safeNext(params.get("next"));
  const [checking, setChecking] = React.useState(true);
  const [busy, setBusy] = React.useState(false);
  const [pending, setPending] = React.useState<string | null>(null);
  const [useRecovery, setUseRecovery] = React.useState(false);
  const { fieldErrors, formError, reset, show } = useApiErrors();

  // A proxy redirect lands here when the short-lived access cookie is missing; a still-valid
  // refresh session lets us go straight back.
  React.useEffect(() => {
    let cancelled = false;
    refreshSession().then((ok) => {
      if (cancelled) return;
      if (ok) router.replace(next);
      else setChecking(false);
    });
    return () => {
      cancelled = true;
    };
  }, [next, router]);

  function done() {
    router.replace(next);
    router.refresh();
  }

  async function onPassword(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    setBusy(true);
    const f = new FormData(e.currentTarget);
    try {
      const r = await api<LoginResponse>("/api/auth/login", {
        body: { email: f.get("email"), password: f.get("password") },
        retry: false,
      });
      if (r.totpRequired && r.pendingToken) setPending(r.pendingToken);
      else done();
    } catch (err) {
      show(err);
    } finally {
      setBusy(false);
    }
  }

  async function onCode(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    setBusy(true);
    const f = new FormData(e.currentTarget);
    try {
      await api("/api/auth/login/totp", {
        body: useRecovery
          ? { pendingToken: pending, recoveryCode: f.get("recoveryCode") }
          : { pendingToken: pending, code: f.get("code") },
        retry: false,
      });
      done();
    } catch (err) {
      show(err);
    } finally {
      setBusy(false);
    }
  }

  if (checking) return <p className="text-sm text-muted-foreground">Checking your session…</p>;

  if (pending) {
    return (
      <form onSubmit={onCode} className="flex flex-col gap-4" noValidate>
        <FormMessage>{formError}</FormMessage>
        {useRecovery ? (
          <Field label="Recovery code" name="recoveryCode" autoComplete="one-time-code" placeholder="XXXXX-XXXXX" required error={fieldErrors.code} autoFocus />
        ) : (
          <Field label="Authenticator code" name="code" inputMode="numeric" autoComplete="one-time-code" maxLength={6} required error={fieldErrors.code} autoFocus />
        )}
        <Button type="submit" size="lg" disabled={busy}>
          {busy ? "Verifying…" : "Verify"}
        </Button>
        <button type="button" className="text-left text-sm text-muted-foreground underline-offset-4 hover:underline" onClick={() => setUseRecovery((v) => !v)}>
          {useRecovery ? "Use your authenticator app instead" : "Lost your device? Use a recovery code"}
        </button>
      </form>
    );
  }

  return (
    <form onSubmit={onPassword} className="flex flex-col gap-4" noValidate>
      <FormMessage>{formError}</FormMessage>
      <Field label="Email" name="email" type="email" autoComplete="email" required error={fieldErrors.email} autoFocus />
      <Field label="Password" name="password" type="password" autoComplete="current-password" required error={fieldErrors.password} />
      <Button type="submit" size="lg" disabled={busy}>
        {busy ? "Signing in…" : "Sign in"}
      </Button>
      <div className="flex justify-between text-sm">
        <Link href="/forgot-password" className="text-muted-foreground hover:text-foreground">
          Forgot password?
        </Link>
        <Link href={`/register${next !== "/" ? `?next=${encodeURIComponent(next)}` : ""}`} className="text-primary">
          Create an account
        </Link>
      </div>
    </form>
  );
}

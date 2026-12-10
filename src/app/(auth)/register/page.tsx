"use client";

import Link from "next/link";
import * as React from "react";
import { AuthCard } from "@/components/auth-card";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Button } from "@/components/ui/button";
import { useTurnstile } from "@/components/turnstile";
import { api } from "@/lib/api";

export default function RegisterPage() {
  const [busy, setBusy] = React.useState(false);
  const [sent, setSent] = React.useState<string | null>(null);
  const { fieldErrors, formError, reset, show } = useApiErrors();
  const human = useTurnstile();

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    setBusy(true);
    const f = new FormData(e.currentTarget);
    try {
      const r = await api<{ message: string }>("/api/auth/register", {
        body: {
          name: f.get("name"),
          email: f.get("email"),
          phone: f.get("phone"),
          password: f.get("password"),
          consent: f.get("consent") === "on",
        },
        retry: false,
        headers: human.headers,
      });
      setSent(r.message);
    } catch (err) {
      human.reset();
      show(err);
    } finally {
      setBusy(false);
    }
  }

  if (sent) {
    return (
      <AuthCard title="Check your email" description={sent}>
        <p className="text-sm text-muted-foreground">
          Open the link in the email to confirm your address, then{" "}
          <Link href="/login" className="text-primary">
            sign in
          </Link>
          .
        </p>
      </AuthCard>
    );
  }

  return (
    <AuthCard title="Create your account" description="It takes less than a minute.">
      <form onSubmit={onSubmit} className="flex flex-col gap-4" noValidate>
        <FormMessage>{formError}</FormMessage>
        <Field label="Full name" name="name" autoComplete="name" required error={fieldErrors.name} autoFocus />
        <Field label="Email" name="email" type="email" autoComplete="email" required error={fieldErrors.email} />
        <Field label="Mobile number (optional)" name="phone" type="tel" autoComplete="tel" error={fieldErrors.phone} hint="Needed later for paid tickets. +91 is assumed." />
        <Field label="Password" name="password" type="password" autoComplete="new-password" required error={fieldErrors.password} hint="8–72 characters. Avoid common passwords." />
        <label className="flex items-start gap-2 text-sm">
          <input type="checkbox" name="consent" className="mt-0.5 size-4 accent-[var(--kumo-brand)]" aria-invalid={fieldErrors.consent ? true : undefined} />
          <span>
            I agree to the{" "}
            <Link href="/privacy" className="text-primary" target="_blank">
              privacy notice
            </Link>
            , including how my details are used for ticketing.
          </span>
        </label>
        {fieldErrors.consent ? <p className="text-sm text-destructive">{fieldErrors.consent}</p> : null}
        {human.widget}
        <Button type="submit" size="lg" disabled={busy || !human.ready}>
          {busy ? "Creating account…" : "Create account"}
        </Button>
        <p className="text-sm text-muted-foreground">
          Already have an account?{" "}
          <Link href="/login" className="text-primary">
            Sign in
          </Link>
        </p>
      </form>
    </AuthCard>
  );
}

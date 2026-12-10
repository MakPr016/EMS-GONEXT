"use client";

import Link from "next/link";
import * as React from "react";
import { AuthCard } from "@/components/auth-card";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Button } from "@/components/ui/button";
import { useTurnstile } from "@/components/turnstile";
import { api } from "@/lib/api";

export default function ForgotPasswordPage() {
  const [busy, setBusy] = React.useState(false);
  const [sent, setSent] = React.useState<string | null>(null);
  const { fieldErrors, formError, reset, show } = useApiErrors();
  const human = useTurnstile();

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    setBusy(true);
    try {
      const r = await api<{ message: string }>("/api/auth/forgot-password", {
        body: { email: new FormData(e.currentTarget).get("email") },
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

  return (
    <AuthCard title="Reset your password" description="We'll email you a link to choose a new one.">
      {sent ? (
        <FormMessage tone="info">{sent}</FormMessage>
      ) : (
        <form onSubmit={onSubmit} className="flex flex-col gap-4" noValidate>
          <FormMessage>{formError}</FormMessage>
          <Field label="Email" name="email" type="email" autoComplete="email" required error={fieldErrors.email} autoFocus />
          {human.widget}
          <Button type="submit" size="lg" disabled={busy || !human.ready}>
            {busy ? "Sending…" : "Send reset link"}
          </Button>
        </form>
      )}
      <p className="mt-4 text-sm text-muted-foreground">
        <Link href="/login" className="text-primary">
          Back to sign in
        </Link>
      </p>
    </AuthCard>
  );
}

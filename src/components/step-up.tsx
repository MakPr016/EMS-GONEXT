"use client";

import * as React from "react";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Button } from "@/components/ui/button";
import { api, ApiError, type User } from "@/lib/api";

/** Runs an action that may need step-up; prompts for password (+code) and retries once. */
export function useStepUp(user: User) {
  const [prompt, setPrompt] = React.useState<null | (() => Promise<void>)>(null);
  const run = React.useCallback(async (action: () => Promise<void>) => {
    try {
      await action();
    } catch (err) {
      if (err instanceof ApiError && err.code === "step_up_required") setPrompt(() => action);
      else throw err;
    }
  }, []);
  const dialog = prompt ? <StepUpForm user={user} onDone={async () => { const a = prompt; setPrompt(null); await a(); }} onCancel={() => setPrompt(null)} /> : null;
  return { run, dialog };
}

export function StepUpForm({ user, onDone, onCancel }: { user: User; onDone: () => Promise<void>; onCancel: () => void }) {
  const { fieldErrors, formError, reset, show } = useApiErrors();
  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    const f = new FormData(e.currentTarget);
    try {
      await api("/api/auth/step-up", { body: { password: f.get("password"), totpCode: f.get("totpCode") ?? "" } });
      await onDone();
    } catch (err) {
      show(err);
    }
  }
  return (
    <form onSubmit={onSubmit} className="mt-4 flex flex-col gap-3 rounded-md border border-border bg-cream p-4" noValidate>
      <p className="text-sm font-medium">Confirm it&apos;s you</p>
      <FormMessage>{formError}</FormMessage>
      <Field label="Password" name="password" type="password" autoComplete="current-password" required error={fieldErrors.password} autoFocus />
      {user.totpEnabled ? <Field label="Authenticator code" name="totpCode" inputMode="numeric" maxLength={6} error={fieldErrors.totpCode ?? fieldErrors.code} /> : null}
      <div className="flex gap-2">
        <Button type="submit" size="sm">
          Confirm
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

"use client";

import { useSearchParams } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { useStepUp } from "@/components/step-up";
import { api, type User } from "@/lib/api";

export function Account() {
  const params = useSearchParams();
  const [user, setUser] = React.useState<User | null>(null);
  const reload = React.useCallback(() => {
    api<{ user: User }>("/api/auth/me").then((r) => setUser(r.user));
  }, []);
  React.useEffect(reload, [reload]);

  if (!user) return <p className="text-sm text-muted-foreground">Loading…</p>;
  const mustEnrol = user.totpRequired && !user.totpEnabled;

  return (
    <div className="flex flex-col gap-6">
      <div>
        <p className="text-mono-label uppercase text-muted-foreground">Account</p>
        <h1 className="mt-1 text-3xl">{user.name}</h1>
        <p className="mt-2 flex flex-wrap items-center gap-2 text-muted-foreground">
          {user.email}
          {user.emailVerified ? <Badge variant="secondary">Verified</Badge> : <Badge variant="outline">Unverified</Badge>}
          {user.isSuperAdmin ? <Badge>Super-admin</Badge> : null}
        </p>
        {user.phone ? <p className="text-sm text-muted-foreground">{user.phone}</p> : null}
      </div>
      {mustEnrol || params.get("setup") === "2fa" ? (
        <FormMessage tone={mustEnrol ? "error" : "info"}>
          {mustEnrol ? "Super-admins must set up two-factor authentication before using anything else." : "Set up two-factor authentication below."}
        </FormMessage>
      ) : null}
      <TwoFactor user={user} onChange={reload} />
      {!mustEnrol ? <ChangePassword user={user} /> : null}
      {!mustEnrol ? <DeleteAccount user={user} /> : null}
    </div>
  );
}

function Section({ title, description, children }: { title: string; description?: string; children: React.ReactNode }) {
  return (
    <Card className="rounded-lg">
      <CardHeader>
        <CardTitle className="text-lg">{title}</CardTitle>
        {description ? <CardDescription>{description}</CardDescription> : null}
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  );
}

function ChangePassword({ user }: { user: User }) {
  const [busy, setBusy] = React.useState(false);
  const { fieldErrors, formError, reset, show } = useApiErrors();
  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    setBusy(true);
    const form = e.currentTarget;
    const f = new FormData(form);
    try {
      await api("/api/auth/change-password", {
        body: { currentPassword: f.get("currentPassword"), newPassword: f.get("newPassword"), totpCode: f.get("totpCode") ?? "" },
      });
      form.reset();
      toast.success("Password changed. Other devices were signed out.");
    } catch (err) {
      show(err);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Section title="Password" description="Changing it signs out every other device.">
      <form onSubmit={onSubmit} className="flex flex-col gap-4" noValidate>
        <FormMessage>{formError}</FormMessage>
        <Field label="Current password" name="currentPassword" type="password" autoComplete="current-password" required error={fieldErrors.currentPassword} />
        <Field label="New password" name="newPassword" type="password" autoComplete="new-password" required error={fieldErrors.newPassword} />
        {user.totpEnabled ? (
          <Field label="Authenticator code" name="totpCode" inputMode="numeric" autoComplete="one-time-code" maxLength={6} error={fieldErrors.totpCode ?? fieldErrors.code} />
        ) : null}
        <Button type="submit" disabled={busy} className="self-start">
          {busy ? "Saving…" : "Change password"}
        </Button>
      </form>
    </Section>
  );
}

function RecoveryCodes({ codes }: { codes: string[] }) {
  return (
    <div className="flex flex-col gap-3 rounded-md border border-border bg-cream p-4">
      <p className="text-sm font-medium">Save these recovery codes somewhere safe. Each works once, and they won&apos;t be shown again.</p>
      <ul className="grid grid-cols-2 gap-1 font-mono text-sm">
        {codes.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ul>
      <Button
        type="button"
        size="sm"
        variant="outline"
        className="self-start"
        onClick={() => navigator.clipboard.writeText(codes.join("\n")).then(() => toast.success("Copied"))}
      >
        Copy codes
      </Button>
    </div>
  );
}

function TwoFactor({ user, onChange }: { user: User; onChange: () => void }) {
  const [setup, setSetup] = React.useState<{ secret: string; qrDataUrl: string } | null>(null);
  const [codes, setCodes] = React.useState<string[] | null>(null);
  const { fieldErrors, formError, reset, show } = useApiErrors();
  const { run, dialog } = useStepUp(user);

  async function begin() {
    reset();
    try {
      setSetup(await api("/api/auth/totp/setup", { method: "POST" }));
    } catch (err) {
      show(err);
    }
  }
  async function enable(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    reset();
    try {
      const r = await api<{ recoveryCodes: string[] }>("/api/auth/totp/enable", { body: { code: new FormData(e.currentTarget).get("code") } });
      setSetup(null);
      setCodes(r.recoveryCodes);
      onChange();
    } catch (err) {
      show(err);
    }
  }
  async function regenerate() {
    reset();
    await run(async () => {
      const r = await api<{ recoveryCodes: string[] }>("/api/auth/totp/recovery-codes", { method: "POST" });
      setCodes(r.recoveryCodes);
    }).catch(show);
  }
  async function disable() {
    reset();
    await run(async () => {
      await api("/api/auth/totp/disable", { method: "POST" });
      toast.success("Two-factor authentication turned off");
      setCodes(null);
      onChange();
    }).catch(show);
  }

  return (
    <Section title="Two-factor authentication" description="Use an authenticator app (Google Authenticator, 1Password, Authy…) for a second sign-in step.">
      <div className="flex flex-col gap-4">
        <FormMessage>{formError}</FormMessage>
        {codes ? <RecoveryCodes codes={codes} /> : null}
        {user.totpEnabled ? (
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="secondary">On</Badge>
            <Button size="sm" variant="outline" onClick={regenerate}>
              New recovery codes
            </Button>
            {!user.isSuperAdmin ? (
              <Button size="sm" variant="destructive" onClick={disable}>
                Turn off
              </Button>
            ) : (
              <span className="text-mono-label text-muted-foreground">Required for super-admins</span>
            )}
          </div>
        ) : setup ? (
          <form onSubmit={enable} className="flex flex-col gap-4" noValidate>
            {/* eslint-disable-next-line @next/next/no-img-element -- data URL from our API */}
            <img src={setup.qrDataUrl} alt="QR code for your authenticator app" width={192} height={192} className="rounded-md border border-border" />
            <p className="text-sm text-muted-foreground">
              Can&apos;t scan? Enter this key: <code className="font-mono text-foreground break-all">{setup.secret}</code>
            </p>
            <Field label="Code from the app" name="code" inputMode="numeric" autoComplete="one-time-code" maxLength={6} required error={fieldErrors.code} autoFocus />
            <Button type="submit" className="self-start">
              Turn on
            </Button>
          </form>
        ) : (
          <Button onClick={begin} className="self-start">
            Set up two-factor authentication
          </Button>
        )}
        {dialog}
      </div>
    </Section>
  );
}

type DeletionPreview = {
  upcomingTickets: number;
  refundTickets: number;
  pendingOrders: number;
  soleAdminOf: { id: string; title: string }[];
  lastSuperAdmin: boolean;
  canDelete: boolean;
};

function DeleteAccount({ user }: { user: User }) {
  const [preview, setPreview] = React.useState<DeletionPreview | null>(null);
  const [confirmed, setConfirmed] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const { formError, reset, show } = useApiErrors();
  const { run, dialog } = useStepUp(user);

  async function start() {
    reset();
    try {
      setPreview((await api<{ preview: DeletionPreview }>("/api/me/deletion")).preview);
    } catch (err) {
      show(err);
    }
  }
  async function remove() {
    reset();
    setBusy(true);
    try {
      await run(async () => {
        await api("/api/me", { method: "DELETE" });
        // A full load drops every bit of signed-in client state.
        // eslint-disable-next-line @next/next/no-location-assign-relative-destination
        window.location.assign("/");
      });
    } catch (err) {
      show(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section title="Delete account" description="Removes your name, phone number, password and sign-in details. This can't be undone.">
      <div className="flex flex-col gap-4">
        <FormMessage>{formError}</FormMessage>
        {!preview ? (
          <Button variant="outline" className="self-start" onClick={start}>
            Delete my account…
          </Button>
        ) : !preview.canDelete ? (
          <FormMessage tone="error">
            {preview.pendingOrders > 0 ? "You have an order awaiting payment. Pay for it or cancel it first. " : null}
            {preview.lastSuperAdmin ? "You're the only super-admin. Make someone else a super-admin first. " : null}
            {preview.soleAdminOf.length > 0 ? (
              <>
                You&apos;re the only admin of {preview.soleAdminOf.map((e) => e.title).join(", ")}. Add another admin to{" "}
                {preview.soleAdminOf.length === 1 ? "it" : "each"} first.
              </>
            ) : null}
          </FormMessage>
        ) : (
          <div className="flex flex-col gap-3 text-sm">
            <ul className="list-disc pl-5 text-muted-foreground">
              <li>
                {preview.upcomingTickets === 0
                  ? "You have no upcoming tickets."
                  : `${preview.upcomingTickets} upcoming ticket${preview.upcomingTickets === 1 ? "" : "s"} will be cancelled and the seats released.`}
              </li>
              {preview.refundTickets > 0 ? (
                <li>
                  {preview.refundTickets} of them {preview.refundTickets === 1 ? "was" : "were"} paid for: the organiser is notified to refund
                  them.
                </li>
              ) : null}
              <li>You&apos;ll leave every event team and be signed out everywhere.</li>
              <li>Paid orders, invoices and receipts are kept, because tax law requires it.</li>
            </ul>
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={confirmed} onChange={(e) => setConfirmed(e.target.checked)} />
              I understand this can&apos;t be undone.
            </label>
            <div className="flex gap-2">
              <Button variant="destructive" disabled={!confirmed || busy} onClick={remove}>
                {busy ? "Deleting…" : "Delete account"}
              </Button>
              <Button variant="ghost" onClick={() => { setPreview(null); setConfirmed(false); }}>
                Cancel
              </Button>
            </div>
          </div>
        )}
        {dialog}
      </div>
    </Section>
  );
}

"use client";

import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { useStepUp } from "@/components/step-up";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { api, ApiError, type User } from "@/lib/api";

export type AdminUser = {
  id: string;
  name: string;
  email: string;
  phone?: string;
  createdAt: string;
  emailVerified: boolean;
  isSuperAdmin: boolean;
  canCreateEvents: boolean;
  disabled: boolean;
  stub: boolean;
  totpEnabled: boolean;
  anonymised: boolean;
};

type Flag = "isSuperAdmin" | "disabled" | "canCreateEvents";

const actions: Record<Flag, { on: string; off: string; confirmOn: string; confirmOff: string }> = {
  canCreateEvents: {
    on: "Allow creating events",
    off: "Stop creating events",
    confirmOn: "Let this person create events?",
    confirmOff: "Stop this person creating new events? Their existing events are unaffected.",
  },
  isSuperAdmin: {
    on: "Make super-admin",
    off: "Remove super-admin",
    confirmOn: "Give this person full control of the platform? They will have to set up two-factor authentication.",
    confirmOff: "Remove this person's super-admin rights?",
  },
  disabled: {
    on: "Disable",
    off: "Enable",
    confirmOn: "Disable this account? The person is signed out everywhere and can't sign in until re-enabled.",
    confirmOff: "Re-enable this account?",
  },
};

export function UserTable({ users, me }: { users: AdminUser[]; me: User }) {
  const router = useRouter();
  const { run, dialog } = useStepUp(me);
  const [busy, setBusy] = React.useState<string | null>(null);

  async function change(u: AdminUser, flag: Flag) {
    const next = !u[flag];
    const a = actions[flag];
    if (!window.confirm(next ? a.confirmOn : a.confirmOff)) return;
    setBusy(u.id + flag);
    try {
      await run(async () => {
        await api(`/api/admin/users/${u.id}`, { method: "PATCH", body: { [flag]: next } });
        toast.success(`${u.name}: ${next ? a.on.toLowerCase() : a.off.toLowerCase()}, done`);
        router.refresh();
      });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Couldn't save. Check your connection.");
    } finally {
      setBusy(null);
    }
  }

  if (users.length === 0) return <p className="mt-6 text-muted-foreground">No users match.</p>;
  return (
    <>
      {dialog}
      <div className="mt-4 overflow-x-auto rounded-lg border border-border">
        <table className="w-full text-sm">
          <thead className="bg-muted/40 text-left text-mono-label text-muted-foreground">
            <tr>
              <th className="px-4 py-2 font-normal">Person</th>
              <th className="px-4 py-2 font-normal">Status</th>
              <th className="px-4 py-2 font-normal">Joined</th>
              <th className="px-4 py-2 font-normal" />
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {users.map((u) => (
              <tr key={u.id} className={u.disabled || u.anonymised ? "opacity-70" : ""}>
                <td className="px-4 py-3">
                  <p className="font-medium">
                    {u.name}
                    {u.id === me.id ? <span className="ml-2 text-xs text-muted-foreground">(you)</span> : null}
                  </p>
                  <p className="text-xs text-muted-foreground">{u.email}</p>
                </td>
                <td className="px-4 py-3">
                  <div className="flex flex-wrap gap-1">
                    {u.isSuperAdmin ? <Badge>Super-admin</Badge> : null}
                    {u.isSuperAdmin && !u.totpEnabled ? <Badge variant="destructive">No 2FA</Badge> : null}
                    {u.canCreateEvents ? <Badge variant="secondary">Creates events</Badge> : null}
                    {u.disabled ? <Badge variant="destructive">Disabled</Badge> : null}
                    {u.stub ? <Badge variant="secondary">Unclaimed</Badge> : null}
                    {!u.stub && !u.emailVerified ? <Badge variant="secondary">Email unverified</Badge> : null}
                    {u.anonymised ? <Badge variant="secondary">Deleted</Badge> : null}
                  </div>
                </td>
                <td className="px-4 py-3 text-muted-foreground">{new Date(u.createdAt).toLocaleDateString("en-IN", { dateStyle: "medium" })}</td>
                <td className="px-4 py-3">
                  {u.anonymised ? null : (
                    <div className="flex flex-wrap justify-end gap-1">
                      {(["canCreateEvents", "isSuperAdmin", "disabled"] as Flag[]).map((f) =>
                        f === "disabled" && u.id === me.id ? null : (
                          <Button
                            key={f}
                            variant={f === "disabled" && !u.disabled ? "ghost" : "outline"}
                            size="sm"
                            className={f === "disabled" && !u.disabled ? "text-destructive" : ""}
                            disabled={busy === u.id + f}
                            onClick={() => change(u, f)}
                          >
                            {u[f] ? actions[f].off : actions[f].on}
                          </Button>
                        ),
                      )}
                    </div>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

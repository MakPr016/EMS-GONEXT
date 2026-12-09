"use client";

import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { api, ApiError } from "@/lib/api";
import { roleLabel, type ManageEvent, type Member } from "@/lib/events";
import { SelectField } from "../../_components/fields";

export function Team({ event, members, meId }: { event: ManageEvent; members: Member[]; meId: string }) {
  const router = useRouter();
  const canManage = event.can.manageTeam && !event.deletedAt;
  const [email, setEmail] = React.useState("");
  const [role, setRole] = React.useState<"coordinator" | "admin">("coordinator");
  const [pending, setPending] = React.useState(false);
  const [busyId, setBusyId] = React.useState<string | null>(null);
  const { fieldErrors, formError, reset, show } = useApiErrors();
  const admins = members.filter((m) => m.role === "admin").length;

  async function add(e: React.FormEvent) {
    e.preventDefault();
    reset();
    setPending(true);
    try {
      await api(`/api/manage/events/${event.id}/members`, { body: { email, role } });
      toast.success(`Added ${email} as ${role}`);
      setEmail("");
      router.refresh();
    } catch (err) {
      show(err);
    } finally {
      setPending(false);
    }
  }

  async function change(m: Member, next: "admin" | "coordinator") {
    setBusyId(m.userId);
    try {
      await api(`/api/manage/events/${event.id}/members/${m.userId}`, { method: "PATCH", body: { role: next } });
      toast.success(`${m.name} is now ${next === "admin" ? "an admin" : "a coordinator"}`);
      router.refresh();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Couldn't change the role");
    } finally {
      setBusyId(null);
    }
  }

  async function remove(m: Member) {
    const self = m.userId === meId;
    if (!window.confirm(self ? "Leave this event's team? You'll lose access to it." : `Remove ${m.name} from the team?`)) return;
    setBusyId(m.userId);
    try {
      await api(`/api/manage/events/${event.id}/members/${m.userId}`, { method: "DELETE" });
      if (self) {
        router.push("/manage");
      } else {
        toast.success(`Removed ${m.name}`);
      }
      router.refresh();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Couldn't remove the member");
    } finally {
      setBusyId(null);
    }
  }

  return (
    <div className="grid max-w-3xl gap-6">
      <section className="rounded-lg border border-border">
        <div className="border-b border-border p-5">
          <h2 className="text-xl">Team</h2>
          <p className="mt-1 text-sm text-muted-foreground">
            Admins manage everything, including price, capacity, status and the team. Coordinators edit details and (from the
            ticketing release) check people in. Roles apply to this event only.
          </p>
        </div>
        <ul className="divide-y divide-border">
          {members.map((m) => {
            const lastAdmin = m.role === "admin" && admins <= 1;
            const self = m.userId === meId;
            return (
              <li key={m.userId} className="flex flex-wrap items-center gap-3 p-4">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-medium">
                    {m.name} {self ? <span className="text-mono-label text-muted-foreground">(you)</span> : null}
                  </p>
                  <p className="truncate text-sm text-muted-foreground">{m.email}</p>
                </div>
                <Badge variant={m.role === "admin" ? "default" : "secondary"}>{roleLabel[m.role]}</Badge>
                {canManage ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={busyId !== null || lastAdmin}
                    title={lastAdmin ? "An event must keep at least one admin" : undefined}
                    onClick={() => change(m, m.role === "admin" ? "coordinator" : "admin")}
                  >
                    {m.role === "admin" ? "Make coordinator" : "Make admin"}
                  </Button>
                ) : null}
                {(canManage || self) && !event.deletedAt ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-destructive"
                    disabled={busyId !== null || lastAdmin}
                    title={lastAdmin ? "An event must keep at least one admin" : undefined}
                    onClick={() => remove(m)}
                  >
                    {self ? "Leave" : "Remove"}
                  </Button>
                ) : null}
              </li>
            );
          })}
        </ul>
      </section>

      {canManage ? (
        <section className="rounded-lg border border-border p-5">
          <h2 className="text-xl">Add someone</h2>
          <p className="mt-1 text-sm text-muted-foreground">They need an account first. Ask them to sign up, then add them by email.</p>
          <form onSubmit={add} className="mt-4 grid gap-4 sm:grid-cols-[1fr_180px_auto] sm:items-end" noValidate>
            <Field label="Email" name="email" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} error={fieldErrors.email} required />
            <SelectField label="Role" value={role} onChange={(e) => setRole(e.target.value as "admin" | "coordinator")} error={fieldErrors.role}>
              <option value="coordinator">Coordinator</option>
              <option value="admin">Admin</option>
            </SelectField>
            <Button type="submit" disabled={pending || !email.trim()}>
              {pending ? "Adding…" : "Add"}
            </Button>
          </form>
          <div className="mt-3">
            <FormMessage>{formError}</FormMessage>
          </div>
        </section>
      ) : null}
    </div>
  );
}

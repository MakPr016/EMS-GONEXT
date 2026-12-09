import type { Metadata } from "next";
import { notFound } from "next/navigation";
import type { User } from "@/lib/api";
import type { Member } from "@/lib/events";
import { serverApi } from "@/lib/server-api";
import { getManagedEvent } from "../../_components/data";
import { Team } from "./team";

export const metadata: Metadata = { title: "Team" };
export const instant = false;

export default async function TeamPage({ params }: PageProps<"/manage/events/[id]/team">) {
  const { id } = await params;
  const [ev, members, me] = await Promise.all([
    getManagedEvent(id),
    serverApi<{ members: Member[] }>(`/api/manage/events/${id}/members`),
    serverApi<{ user: User }>("/api/auth/me"),
  ]);
  if (!ev.ok || !members.ok) notFound();
  return <Team event={ev.data.event} members={members.data.members} meId={me.ok ? me.data.user.id : ""} />;
}

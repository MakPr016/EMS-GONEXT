import type { Metadata } from "next";
import Link from "next/link";
import { serverApi } from "@/lib/server-api";
import { EventForm } from "../_components/event-form";

export const metadata: Metadata = { title: "New event" };
export const instant = false;

export default async function NewEventPage() {
  const r = await serverApi<{ canCreate: boolean }>("/api/manage/events?scope=active");
  if (!r.ok || !r.data.canCreate) {
    return (
      <div className="max-w-xl">
        <h1 className="text-4xl">New event</h1>
        <p className="mt-4 text-muted-foreground">
          Your account can&apos;t create events yet. A super-admin can enable event creation for you.{" "}
          <Link href="/manage" className="underline underline-offset-4">
            Back to your events
          </Link>
        </p>
      </div>
    );
  }
  return (
    <div className="max-w-3xl">
      <p className="text-mono-label uppercase text-muted-foreground">New event</p>
      <h1 className="mt-1 text-4xl">Create an event</h1>
      <p className="mt-2 text-muted-foreground">It starts as a draft that only your team can see. Add a cover image and publish when it&apos;s ready.</p>
      <div className="mt-8">
        <EventForm />
      </div>
    </div>
  );
}

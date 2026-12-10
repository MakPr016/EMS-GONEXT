import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { CoverUpload } from "../_components/cover-upload";
import { getManagedEvent } from "../_components/data";
import { EventForm } from "../_components/event-form";
import { JobsBanner } from "../_components/jobs-banner";

export const instant = false;

export async function generateMetadata({ params }: PageProps<"/manage/events/[id]">): Promise<Metadata> {
  const r = await getManagedEvent((await params).id);
  return { title: r.ok ? r.data.event.title : "Event" };
}

export default async function ManagedEventPage({ params }: PageProps<"/manage/events/[id]">) {
  const r = await getManagedEvent((await params).id);
  if (!r.ok) notFound();
  const e = r.data.event;
  return (
    <div className="grid max-w-3xl gap-6">
      <JobsBanner eventId={e.id} />
      <CoverUpload event={e} />
      {/* key: a refresh after saving resets the form to the stored version */}
      <EventForm key={e.version} event={e} />
    </div>
  );
}

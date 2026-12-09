import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { serverApi } from "@/lib/server-api";
import { getManagedEvent } from "../../_components/data";
import { History, type HistoryPageData } from "./history";

export const metadata: Metadata = { title: "History" };
export const instant = false;

export default async function HistoryPage({ params }: PageProps<"/manage/events/[id]/history">) {
  const { id } = await params;
  const [ev, page] = await Promise.all([getManagedEvent(id), serverApi<HistoryPageData>(`/api/manage/events/${id}/history`)]);
  if (!ev.ok || !page.ok) notFound();
  return <History eventId={id} timezone={ev.data.event.timezone} initial={page.data} />;
}

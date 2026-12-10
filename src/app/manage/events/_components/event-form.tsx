"use client";

import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Field, FormMessage, useApiErrors } from "@/components/form";
import { MarkdownView } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import { api, ApiError } from "@/lib/api";
import { paiseToRupees, rupeesToPaise, type ManageEvent } from "@/lib/events";
import { Section, SelectField, TextareaField } from "./fields";

type Values = {
  title: string;
  summary: string;
  descriptionMd: string;
  timezone: string;
  startsAt: string;
  endsAt: string;
  venueName: string;
  venueAddress: string;
  venueMapUrl: string;
  onlineUrl: string;
  price: string;
  capacity: string;
  maxPerOrder: string;
  maxPerUser: string;
  regOpensAt: string;
  regClosesAt: string;
  slug: string;
};

function initial(e?: ManageEvent): Values {
  return {
    title: e?.title ?? "",
    summary: e?.summary ?? "",
    descriptionMd: e?.descriptionMd ?? "",
    timezone: e?.timezone ?? "Asia/Kolkata",
    startsAt: e?.startsAtLocal ?? "",
    endsAt: e?.endsAtLocal ?? "",
    venueName: e?.venue?.name ?? "",
    venueAddress: e?.venue?.address ?? "",
    venueMapUrl: e?.venue?.mapUrl ?? "",
    onlineUrl: e?.onlineUrl ?? "",
    price: e ? paiseToRupees(e.pricePaise) : "0",
    capacity: String(e?.capacity ?? 100),
    maxPerOrder: String(e?.maxPerOrder ?? 5),
    maxPerUser: String(e?.maxPerUser ?? 10),
    regOpensAt: e?.regOpensAtLocal ?? "",
    regClosesAt: e?.regClosesAtLocal ?? "",
    slug: e?.slug ?? "",
  };
}

function useTimezones(current: string) {
  return React.useMemo(() => {
    let zones: string[] = [];
    try {
      zones = Intl.supportedValuesOf("timeZone");
    } catch {
      zones = [];
    }
    if (!zones.includes(current)) zones = [current, ...zones];
    if (!zones.includes("Asia/Kolkata")) zones = ["Asia/Kolkata", ...zones];
    return zones;
  }, [current]);
}

/** Create (no event) or edit an event. Fields the caller can't change are read-only. */
export function EventForm({ event }: { event?: ManageEvent }) {
  const router = useRouter();
  const editing = !!event;
  const [v, setV] = React.useState<Values>(() => initial(event));
  const [preview, setPreview] = React.useState(false);
  const [pending, setPending] = React.useState(false);
  const [conflict, setConflict] = React.useState(false);
  const { fieldErrors, formError, reset, show } = useApiErrors();
  const zones = useTimezones(v.timezone);

  const canDetails = !event || event.can.editDetails;
  const canSales = !event || event.can.editSales;
  const slugLocked = !!event && event.everPublished;

  const set = (k: keyof Values) => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>) =>
    setV((s) => ({ ...s, [k]: e.target.value }));

  function payload(): Record<string, unknown> | null {
    const price = rupeesToPaise(v.price);
    if (price === null) {
      show(new ApiError(422, { code: "invalid", message: "Enter a price in rupees, e.g. 499 or 499.50", field: "pricePaise" }));
      return null;
    }
    const venue = v.venueName || v.venueAddress || v.venueMapUrl ? { name: v.venueName, address: v.venueAddress, mapUrl: v.venueMapUrl } : null;
    const body: Record<string, unknown> = {
      title: v.title,
      summary: v.summary,
      descriptionMd: v.descriptionMd,
      timezone: v.timezone,
      startsAt: v.startsAt,
      endsAt: v.endsAt,
      venue,
      onlineUrl: v.onlineUrl || null,
    };
    if (canSales) {
      Object.assign(body, {
        pricePaise: price,
        capacity: Number(v.capacity),
        maxPerOrder: Number(v.maxPerOrder),
        maxPerUser: Number(v.maxPerUser),
        regOpensAt: v.regOpensAt || null,
        regClosesAt: v.regClosesAt || null,
      });
      if (!slugLocked && v.slug && v.slug !== event?.slug) body.slug = v.slug;
    }
    if (event) body.version = event.version;
    return body;
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    reset();
    setConflict(false);
    const body = payload();
    if (!body) return;
    setPending(true);
    try {
      if (event) {
        await api(`/api/manage/events/${event.id}`, { method: "PATCH", body });
        toast.success("Changes saved");
        router.refresh();
      } else {
        const r = await api<{ event: ManageEvent }>("/api/manage/events", { body });
        toast.success("Draft created");
        router.push(`/manage/events/${r.event.id}`);
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === "version_conflict") setConflict(true);
      else show(err);
    } finally {
      setPending(false);
    }
  }

  const fe = (k: string) => fieldErrors[k];

  return (
    <form onSubmit={submit} className="grid gap-6" noValidate>
      {conflict ? (
        <FormMessage>
          Someone else changed this event while you were editing.{" "}
          <button type="button" className="underline underline-offset-4" onClick={() => router.refresh()}>
            Reload the latest version
          </button>{" "}
          (your unsaved changes will be lost).
        </FormMessage>
      ) : null}
      <FormMessage>{formError}</FormMessage>

      <Section title="Basics" locked={canDetails ? undefined : "Read-only"}>
        <Field label="Title" name="title" value={v.title} onChange={set("title")} error={fe("title")} maxLength={140} required disabled={!canDetails} />
        <Field
          label="Summary"
          name="summary"
          value={v.summary}
          onChange={set("summary")}
          error={fe("summary")}
          maxLength={300}
          hint="One line shown in listings and link previews"
          disabled={!canDetails}
        />
        <div className="grid gap-2">
          <div className="flex items-center justify-between">
            <span className="text-sm font-medium">Description</span>
            <div className="flex gap-1 text-sm">
              <button type="button" onClick={() => setPreview(false)} className={preview ? "text-muted-foreground" : "font-medium"} aria-pressed={!preview}>
                Write
              </button>
              <span className="text-muted-foreground">/</span>
              <button type="button" onClick={() => setPreview(true)} className={preview ? "font-medium" : "text-muted-foreground"} aria-pressed={preview}>
                Preview
              </button>
            </div>
          </div>
          {preview ? (
            <div className="min-h-40 rounded-2xl border border-border p-4">
              {v.descriptionMd.trim() ? <MarkdownView source={v.descriptionMd} /> : <p className="text-muted-foreground">Nothing to preview.</p>}
            </div>
          ) : (
            <TextareaField
              label="Description (Markdown)"
              className="[&>label]:sr-only"
              name="descriptionMd"
              value={v.descriptionMd}
              onChange={set("descriptionMd")}
              error={fe("descriptionMd")}
              rows={12}
              placeholder={"## About\n\nWhat attendees should know. **Markdown** works: lists, links, headings."}
              hint="Markdown: headings, lists, links, bold and tables. HTML is not allowed."
              disabled={!canDetails}
            />
          )}
        </div>
      </Section>

      <Section title="When">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Starts" name="startsAt" type="datetime-local" value={v.startsAt} onChange={set("startsAt")} error={fe("startsAt")} required disabled={!canDetails} />
          <Field label="Ends" name="endsAt" type="datetime-local" value={v.endsAt} onChange={set("endsAt")} error={fe("endsAt")} required disabled={!canDetails} />
        </div>
        <SelectField label="Timezone" name="timezone" value={v.timezone} onChange={set("timezone")} error={fe("timezone")} disabled={!canDetails} hint="Times are in this timezone">
          {zones.map((z) => (
            <option key={z} value={z}>
              {z.replace(/_/g, " ")}
            </option>
          ))}
        </SelectField>
      </Section>

      <Section title="Where" description="Add a venue, an online link, or both. The online link is shown only to ticket holders.">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Venue name" name="venue.name" value={v.venueName} onChange={set("venueName")} error={fe("venue.name")} maxLength={200} disabled={!canDetails} />
          <Field label="Map link" name="venue.mapUrl" type="url" value={v.venueMapUrl} onChange={set("venueMapUrl")} error={fe("venue.mapUrl")} placeholder="https://maps.app.goo.gl/…" disabled={!canDetails} />
        </div>
        <Field label="Address" name="venue.address" value={v.venueAddress} onChange={set("venueAddress")} error={fe("venue.address")} maxLength={500} disabled={!canDetails} />
        <Field
          label="Online link"
          name="onlineUrl"
          type="url"
          value={v.onlineUrl}
          onChange={set("onlineUrl")}
          error={fe("onlineUrl")}
          placeholder="https://meet.example.com/…"
          hint="https:// only"
          disabled={!canDetails}
        />
      </Section>

      <Section title="Tickets" locked={canSales ? undefined : "Admins only"} description="One price for every ticket. Use 0 for a free event.">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Price (₹)" name="pricePaise" inputMode="decimal" value={v.price} onChange={set("price")} error={fe("pricePaise")} disabled={!canSales} />
          <Field
            label="Capacity"
            name="capacity"
            type="number"
            min={1}
            value={v.capacity}
            onChange={set("capacity")}
            error={fe("capacity")}
            disabled={!canSales}
            hint={event ? `${event.soldCount} sold · ${event.reservedCount} on hold` : undefined}
          />
          <Field label="Tickets per order" name="maxPerOrder" type="number" min={1} max={20} value={v.maxPerOrder} onChange={set("maxPerOrder")} error={fe("maxPerOrder")} disabled={!canSales} />
          <Field label="Tickets per person" name="maxPerUser" type="number" min={1} max={100} value={v.maxPerUser} onChange={set("maxPerUser")} error={fe("maxPerUser")} disabled={!canSales} />
          <Field label="Registration opens" name="regOpensAt" type="datetime-local" value={v.regOpensAt} onChange={set("regOpensAt")} error={fe("regOpensAt")} hint="Empty: as soon as it's published" disabled={!canSales} />
          <Field label="Registration closes" name="regClosesAt" type="datetime-local" value={v.regClosesAt} onChange={set("regClosesAt")} error={fe("regClosesAt")} hint="Empty: when the event ends" disabled={!canSales} />
        </div>
      </Section>

      {editing ? (
        <Section title="Link" locked={slugLocked ? "Fixed after publishing" : canSales ? undefined : "Admins only"}>
          <Field
            label="Event address"
            name="slug"
            value={v.slug}
            onChange={set("slug")}
            error={fe("slug")}
            hint={`/events/${v.slug || "…"}`}
            disabled={slugLocked || !canSales}
          />
        </Section>
      ) : null}

      {canDetails || canSales ? (
        <div className="sticky bottom-0 -mx-1 flex justify-end gap-2 border-t border-border bg-background/95 px-1 py-3 backdrop-blur">
          {editing ? (
            <Button type="button" variant="ghost" onClick={() => { reset(); setV(initial(event)); }} disabled={pending}>
              Discard changes
            </Button>
          ) : null}
          <Button type="submit" disabled={pending}>
            {pending ? "Saving…" : editing ? "Save changes" : "Create draft"}
          </Button>
        </div>
      ) : null}
    </form>
  );
}

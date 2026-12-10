"use client";

import { ImageIcon } from "lucide-react";
import { useRouter } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { api, ApiError, apiUpload } from "@/lib/api";
import type { ManageEvent } from "@/lib/events";

const MAX_BYTES = 10 * 1024 * 1024;
const TYPES = ["image/jpeg", "image/png", "image/webp"];

/** Banner image: uploads go straight to the server, which validates, crops to 16:9 and re-encodes. */
export function CoverUpload({ event }: { event: ManageEvent }) {
  const router = useRouter();
  const input = React.useRef<HTMLInputElement>(null);
  const [busy, setBusy] = React.useState<"upload" | "remove" | null>(null);
  const [error, setError] = React.useState("");
  const [localPreview, setLocalPreview] = React.useState<string | null>(null);
  const canEdit = event.can.editDetails;

  React.useEffect(() => () => {
    if (localPreview) URL.revokeObjectURL(localPreview);
  }, [localPreview]);

  async function onFile(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    setError("");
    if (!TYPES.includes(file.type)) return setError("Choose a JPEG, PNG or WebP image.");
    if (file.size > MAX_BYTES) return setError("Images must be 10 MB or smaller.");
    setLocalPreview(URL.createObjectURL(file));
    setBusy("upload");
    try {
      await apiUpload(`/api/manage/events/${event.id}/cover`, file);
      toast.success("Cover image updated");
      router.refresh();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Upload failed. Check your connection and try again.");
      setLocalPreview(null);
    } finally {
      setBusy(null);
    }
  }

  async function remove() {
    setError("");
    setBusy("remove");
    try {
      await api(`/api/manage/events/${event.id}/cover`, { method: "DELETE" });
      setLocalPreview(null);
      router.refresh();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Couldn't remove the image.");
    } finally {
      setBusy(null);
    }
  }

  const src = localPreview ?? event.cover?.lg;
  return (
    <section className="rounded-lg border border-border p-5 md:p-6">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 className="text-xl">Cover image</h2>
        <span className="text-mono-label text-muted-foreground">16:9 · at least 800 × 450 · JPEG, PNG or WebP · max 10 MB</span>
      </div>
      <div className="relative mt-4 aspect-video w-full overflow-hidden rounded-md border border-border bg-cream">
        {src ? (
          // eslint-disable-next-line @next/next/no-img-element
          <img src={src} alt="Event cover" className="size-full object-cover" />
        ) : (
          <div className="flex size-full flex-col items-center justify-center gap-2 text-muted-foreground">
            <ImageIcon className="size-8" aria-hidden />
            <span className="text-sm">No cover image yet</span>
          </div>
        )}
        {busy === "upload" ? (
          <div className="absolute inset-0 flex items-center justify-center bg-background/70 text-sm font-medium" role="status">
            Processing image…
          </div>
        ) : null}
      </div>
      <p className="mt-2 text-mono-label text-muted-foreground">The image is centre-cropped to 16:9 for the banner and to 1200 × 630 for link previews. Photo metadata (such as location) is removed.</p>
      {error ? (
        <p role="alert" className="mt-2 text-sm text-destructive">
          {error}
        </p>
      ) : null}
      {canEdit ? (
        <div className="mt-4 flex gap-2">
          <input ref={input} type="file" accept={TYPES.join(",")} className="sr-only" onChange={onFile} tabIndex={-1} aria-hidden />
          <Button type="button" variant="outline" onClick={() => input.current?.click()} disabled={busy !== null}>
            {event.cover ? "Replace image" : "Upload image"}
          </Button>
          {event.cover ? (
            <Button type="button" variant="ghost" onClick={remove} disabled={busy !== null}>
              {busy === "remove" ? "Removing…" : "Remove"}
            </Button>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}

"use client";

import * as React from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api, ApiError } from "@/lib/api";
import type { CheckinResult, TeamTicket, TicketCounts } from "@/lib/tickets";
import { cn } from "@/lib/utils";

// QR decoding: the browser's Barcode Detection API where it exists (Chrome and Edge), else
// jsQR (Safari, Firefox), loaded only then. Either way frames never leave the device.
type DetectedBarcode = { rawValue: string };
type BarcodeDetectorLike = { detect(source: CanvasImageSource): Promise<DetectedBarcode[]> };
type BarcodeDetectorCtor = new (opts: { formats: string[] }) => BarcodeDetectorLike;
type Decode = (video: HTMLVideoElement) => Promise<string | null>;

// Frames are scaled down before jsQR reads them: a ticket QR fills much of the frame, and
// smaller frames keep decoding fast on older phones.
const JSQR_MAX_SIDE = 640;

async function makeDecoder(): Promise<Decode> {
  const Native = (window as unknown as { BarcodeDetector?: BarcodeDetectorCtor }).BarcodeDetector;
  if (Native) {
    try {
      const detector = new Native({ formats: ["qr_code"] });
      return async (video) => (await detector.detect(video))[0]?.rawValue ?? null;
    } catch {
      // some browsers expose the API without QR support; fall through to jsQR
    }
  }
  const { default: jsQR } = await import("jsqr");
  const canvas = document.createElement("canvas");
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  if (!ctx) throw new Error("no canvas");
  return async (video) => {
    const scale = Math.min(1, JSQR_MAX_SIDE / Math.max(video.videoWidth, video.videoHeight));
    const w = Math.round(video.videoWidth * scale);
    const h = Math.round(video.videoHeight * scale);
    if (!w || !h) return null;
    canvas.width = w;
    canvas.height = h;
    ctx.drawImage(video, 0, 0, w, h);
    const img = ctx.getImageData(0, 0, w, h);
    return jsQR(img.data, w, h, { inversionAttempts: "dontInvert" })?.data || null;
  };
}

// What the door team sees after each scan. "offline" and "error" mean nothing was recorded.
type Outcome =
  | { kind: CheckinResult["result"]; ticket?: TeamTicket; at: number }
  | { kind: "offline" | "error"; message: string; at: number };

const SAME_CODE_PAUSE_MS = 4000;

export function Scanner({ eventId, initialCounts }: { eventId: string; initialCounts: TicketCounts }) {
  const [counts, setCounts] = React.useState(initialCounts);
  const [outcome, setOutcome] = React.useState<Outcome | null>(null);
  const [recent, setRecent] = React.useState<Outcome[]>([]);
  const [manual, setManual] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [camera, setCamera] = React.useState<"off" | "starting" | "on" | "unsupported" | "denied">("off");
  const videoRef = React.useRef<HTMLVideoElement>(null);
  const streamRef = React.useRef<MediaStream | null>(null);
  const timerRef = React.useRef<number | null>(null);
  const lastRef = React.useRef<{ code: string; at: number }>({ code: "", at: 0 });
  const inFlight = React.useRef(false);

  const submit = React.useCallback(
    async (code: string) => {
      const now = Date.now();
      if (inFlight.current) return;
      if (code === lastRef.current.code && now - lastRef.current.at < SAME_CODE_PAUSE_MS) return;
      lastRef.current = { code, at: now };
      inFlight.current = true;
      setBusy(true);
      let o: Outcome;
      try {
        if (typeof navigator !== "undefined" && !navigator.onLine) throw new TypeError("offline");
        const r = await api<CheckinResult>("/api/manage/checkin", { body: { eventId, code } });
        setCounts(r.counts);
        o = { kind: r.result, ticket: r.ticket, at: Date.now() };
      } catch (e) {
        if (e instanceof ApiError) {
          o = { kind: "error", message: e.message, at: Date.now() };
        } else {
          o = { kind: "offline", message: "No connection", at: Date.now() };
        }
      } finally {
        inFlight.current = false;
        setBusy(false);
      }
      setOutcome(o);
      setRecent((rs) => [o, ...rs].slice(0, 12));
      if (typeof navigator !== "undefined" && "vibrate" in navigator) {
        navigator.vibrate(o.kind === "checked_in" ? 80 : [60, 60, 60]);
      }
    },
    [eventId],
  );

  const stopCamera = React.useCallback(() => {
    if (timerRef.current !== null) window.clearInterval(timerRef.current);
    timerRef.current = null;
    streamRef.current?.getTracks().forEach((t) => t.stop());
    streamRef.current = null;
  }, []);

  React.useEffect(() => stopCamera, [stopCamera]);

  async function startCamera() {
    if (!navigator.mediaDevices?.getUserMedia) {
      setCamera("unsupported");
      return;
    }
    setCamera("starting");
    let decode: Decode;
    try {
      decode = await makeDecoder();
    } catch {
      setCamera("unsupported");
      return;
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ video: { facingMode: { ideal: "environment" } }, audio: false });
      streamRef.current = stream;
      const video = videoRef.current;
      if (!video) return;
      video.srcObject = stream;
      await video.play();
      setCamera("on");
      let detecting = false;
      timerRef.current = window.setInterval(async () => {
        if (detecting || inFlight.current || video.readyState < 2) return;
        detecting = true;
        try {
          const code = await decode(video);
          if (code) void submit(code);
        } catch {
          // a frame that can't be read; try the next one
        } finally {
          detecting = false;
        }
      }, 250);
    } catch {
      stopCamera();
      setCamera("denied");
    }
  }

  async function onManual(e: React.FormEvent) {
    e.preventDefault();
    const code = manual.trim();
    if (!code) return;
    lastRef.current = { code: "", at: 0 }; // a deliberate retype always goes through
    await submit(code);
    setManual("");
  }

  async function undo(t: TeamTicket) {
    try {
      const r = await api<CheckinResult>("/api/manage/checkin/undo", { body: { eventId, ticketNo: t.ticketNo } });
      setCounts(r.counts);
      const o: Outcome = { kind: "undone", ticket: r.ticket, at: Date.now() };
      setOutcome(o);
      setRecent((rs) => [o, ...rs].slice(0, 12));
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : "Couldn't undo: no connection. Nothing changed.");
    }
  }

  const admitted = counts.valid + counts.checkedIn;
  return (
    <div className="grid max-w-4xl gap-6 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <div>
        <div className="relative aspect-square overflow-hidden rounded-lg border border-border bg-black">
          <video ref={videoRef} playsInline muted className={cn("size-full object-cover", camera === "on" ? "" : "hidden")} />
          {camera !== "on" ? (
            <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 p-6 text-center text-sm text-white/80">
              {camera === "unsupported" ? (
                <p>This browser can&apos;t use the camera here (it needs HTTPS or localhost). Type ticket numbers below instead.</p>
              ) : camera === "denied" ? (
                <>
                  <p>The camera couldn&apos;t start. Allow camera access for this site, then try again.</p>
                  <Button variant="secondary" onClick={startCamera}>
                    Try again
                  </Button>
                </>
              ) : (
                <Button onClick={startCamera} disabled={camera === "starting"}>
                  {camera === "starting" ? "Starting camera…" : "Start camera"}
                </Button>
              )}
            </div>
          ) : (
            <div className="pointer-events-none absolute inset-[18%] rounded-lg border-2 border-white/70" aria-hidden />
          )}
        </div>
        <form onSubmit={onManual} className="mt-3 flex gap-2">
          <Input
            value={manual}
            onChange={(e) => setManual(e.target.value)}
            placeholder="Ticket number, e.g. T7K2M9QX4B1C"
            aria-label="Ticket number"
            autoCapitalize="characters"
            autoComplete="off"
            spellCheck={false}
          />
          <Button type="submit" disabled={busy || !manual.trim()}>
            Check in
          </Button>
        </form>
      </div>

      <div>
        <p className="text-mono-label text-muted-foreground">Checked in</p>
        <p className="text-4xl">
          {counts.checkedIn} <span className="text-xl text-muted-foreground">/ {admitted}</span>
        </p>
        <div aria-live="assertive" className="mt-4">
          {outcome ? <OutcomeCard o={outcome} onUndo={undo} /> : <p className="text-sm text-muted-foreground">Scan a ticket to begin.</p>}
          {busy ? <p className="mt-2 text-sm text-muted-foreground">Checking…</p> : null}
        </div>
        {recent.length > 1 ? (
          <div className="mt-6">
            <p className="text-mono-label text-muted-foreground">Recent scans</p>
            <ul className="mt-2 divide-y divide-border rounded-md border border-border text-sm">
              {recent.slice(1).map((o) => (
                <li key={o.at} className="flex items-center justify-between gap-3 px-3 py-2">
                  <span className="min-w-0 truncate">{"ticket" in o && o.ticket ? o.ticket.attendeeName : "—"}</span>
                  <span className="shrink-0 text-muted-foreground">{headline(o)}</span>
                </li>
              ))}
            </ul>
          </div>
        ) : null}
      </div>
    </div>
  );
}

function headline(o: Outcome): string {
  switch (o.kind) {
    case "checked_in":
      return "Checked in";
    case "already_checked_in":
      return "Already checked in";
    case "cancelled":
      return "Cancelled ticket";
    case "wrong_event":
      return "Ticket for another event";
    case "invalid":
      return "Not a valid ticket";
    case "undone":
      return "Check-in undone";
    case "offline":
      return "Offline — scan NOT recorded";
    case "error":
      return "Not recorded";
  }
}

function OutcomeCard({ o, onUndo }: { o: Outcome; onUndo: (t: TeamTicket) => void }) {
  const ok = o.kind === "checked_in";
  const warn = o.kind === "already_checked_in" || o.kind === "undone";
  const t = "ticket" in o ? o.ticket : undefined;
  const time = (iso?: string) => (iso ? new Date(iso).toLocaleTimeString("en-IN", { hour: "numeric", minute: "2-digit" }) : "");
  return (
    <div
      role="status"
      className={cn(
        "rounded-lg border-2 p-5",
        ok ? "border-green-600 bg-green-600/10" : warn ? "border-amber-500 bg-amber-500/10" : "border-destructive bg-destructive/10",
      )}
    >
      <p className={cn("text-2xl font-medium", ok ? "text-green-700 dark:text-green-400" : warn ? "text-amber-700 dark:text-amber-400" : "text-destructive")}>
        {headline(o)}
      </p>
      {t ? (
        <>
          <p className="mt-2 text-xl">{t.attendeeName}</p>
          <p className="text-mono-label text-muted-foreground">{t.ticketNo}</p>
        </>
      ) : null}
      {o.kind === "already_checked_in" && t ? (
        <p className="mt-2 text-sm">
          First scanned at {time(t.checkedInAt)}
          {t.checkedInBy ? ` by ${t.checkedInBy}` : ""}. Don&apos;t admit twice.
        </p>
      ) : null}
      {o.kind === "wrong_event" ? <p className="mt-2 text-sm">This is a genuine ticket, but for a different event.</p> : null}
      {o.kind === "invalid" ? <p className="mt-2 text-sm">Unreadable, forged or unknown. Check the ticket number by hand.</p> : null}
      {o.kind === "offline" ? (
        <p className="mt-2 text-sm">The scanner has no connection, so this person was not checked in. Reconnect and scan again.</p>
      ) : null}
      {o.kind === "error" ? <p className="mt-2 text-sm">{o.message}. This person was not checked in.</p> : null}
      {o.kind === "checked_in" && t ? (
        <Button variant="ghost" size="sm" className="mt-3" onClick={() => onUndo(t)}>
          Undo
        </Button>
      ) : null}
    </div>
  );
}

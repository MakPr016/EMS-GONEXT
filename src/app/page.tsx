import Link from "next/link";
import { buttonVariants } from "@/components/ui/button";

export default function Home() {
  return (
    <main className="flex flex-1 flex-col">
      <section className="bg-canvas-brand px-6 py-24">
        <div className="mx-auto flex max-w-3xl flex-col items-center gap-8 text-center">
          <p className="text-mono-label uppercase tracking-wide text-cream/80">Events, simply</p>
          <h1 className="text-5xl leading-none md:text-[56px]">Find what&apos;s happening. Host what&apos;s next.</h1>
          <p className="max-w-xl text-lg text-cream/90">
            Discover events, get your ticket in seconds, and walk in with a QR code.
          </p>
          <Link href="/register" className={buttonVariants({ size: "lg", className: "h-[46px] bg-cream px-6 text-ink hover:bg-kumo-brand-hover hover:text-cream" })}>
            Create your account
          </Link>
        </div>
      </section>
      <section className="mx-auto w-full max-w-5xl px-6 py-16">
        <p className="text-mono-label uppercase text-muted-foreground">Coming up</p>
        <h2 className="mt-2 text-4xl">Upcoming events</h2>
        <p className="mt-4 text-muted-foreground">The event directory arrives in the next release.</p>
      </section>
    </main>
  );
}

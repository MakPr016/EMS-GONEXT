import type { Metadata } from "next";

export const metadata: Metadata = { title: "Privacy notice" };

// Placeholder notice; the reviewed text replaces this before launch (DPDP, plan Phase 7).
export default function PrivacyPage() {
  return (
    <main className="mx-auto w-full max-w-2xl px-6 py-16">
      <p className="text-mono-label uppercase text-muted-foreground">Version 2026-12</p>
      <h1 className="mt-2 text-4xl">Privacy notice</h1>
      <div className="mt-6 flex flex-col gap-4 text-muted-foreground">
        <p>We collect your name, email address and (optionally) mobile number to run your account and issue tickets.</p>
        <p>Organisers of events you register for see the details needed to admit you. Payments are processed by Cashfree.</p>
        <p>You can delete your account at any time from your account settings; records we must keep by law (orders and invoices) are retained in anonymised form.</p>
        <p className="text-sm">This is a placeholder pending legal review.</p>
      </div>
    </main>
  );
}

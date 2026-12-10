import type { Metadata } from "next";
import { Suspense } from "react";
import { AuthCard } from "@/components/auth-card";
import { SetPassword } from "@/components/token-forms";

export const metadata: Metadata = { title: "Set up your account", referrer: "no-referrer" };

export default function Page() {
  return (
    <AuthCard title="Set up your account" description="Choose a password to start using your account.">
      <Suspense fallback={<p className="text-sm text-muted-foreground">Loading…</p>}>
        <SetPassword mode="claim" />
      </Suspense>
    </AuthCard>
  );
}

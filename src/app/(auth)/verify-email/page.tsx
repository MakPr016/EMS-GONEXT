import type { Metadata } from "next";
import { Suspense } from "react";
import { AuthCard } from "@/components/auth-card";
import { VerifyEmail } from "@/components/token-forms";

export const metadata: Metadata = { title: "Confirm your email", referrer: "no-referrer" };

export default function Page() {
  return (
    <AuthCard title="Confirm your email">
      <Suspense fallback={<p className="text-sm text-muted-foreground">Loading…</p>}>
        <VerifyEmail />
      </Suspense>
    </AuthCard>
  );
}

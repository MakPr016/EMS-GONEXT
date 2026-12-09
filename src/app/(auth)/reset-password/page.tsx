import type { Metadata } from "next";
import { Suspense } from "react";
import { AuthCard } from "@/components/auth-card";
import { SetPassword } from "@/components/token-forms";

export const metadata: Metadata = { title: "Choose a new password", referrer: "no-referrer" };

export default function Page() {
  return (
    <AuthCard title="Choose a new password">
      <Suspense fallback={<p className="text-sm text-muted-foreground">Loading…</p>}>
        <SetPassword mode="reset" />
      </Suspense>
    </AuthCard>
  );
}

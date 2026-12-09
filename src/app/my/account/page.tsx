import type { Metadata } from "next";
import { Suspense } from "react";
import { Account } from "./account";

export const metadata: Metadata = { title: "Account" };

export default function AccountPage() {
  return (
    <Suspense fallback={<p className="text-sm text-muted-foreground">Loading…</p>}>
      <Account />
    </Suspense>
  );
}

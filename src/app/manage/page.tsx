import type { Metadata } from "next";

export const metadata: Metadata = { title: "Manage" };

export default function ManageHome() {
  return (
    <div>
      <p className="text-mono-label uppercase text-muted-foreground">Dashboard</p>
      <h1 className="mt-1 text-4xl">Events you manage</h1>
      <div className="mt-8 rounded-lg border border-border p-6">
        <p className="text-muted-foreground">
          Events where you&apos;re an admin or coordinator will appear here. Event management arrives in the next release.
        </p>
      </div>
    </div>
  );
}

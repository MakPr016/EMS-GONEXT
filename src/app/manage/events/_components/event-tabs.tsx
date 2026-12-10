"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { cn } from "@/lib/utils";

export function EventTabs({ id }: { id: string }) {
  const path = usePathname();
  const base = `/manage/events/${id}`;
  const tabs = [
    { href: base, label: "Details" },
    { href: `${base}/stats`, label: "Stats" },
    { href: `${base}/orders`, label: "Orders" },
    { href: `${base}/attendees`, label: "Attendees" },
    { href: `${base}/checkin`, label: "Check-in" },
    { href: `${base}/team`, label: "Team" },
    { href: `${base}/history`, label: "History" },
  ];
  return (
    <nav className="mt-6 flex gap-1 border-b border-border" aria-label="Event sections">
      {tabs.map((t) => {
        const active = t.href === base ? path === base : path.startsWith(t.href);
        return (
          <Link
            key={t.href}
            href={t.href}
            aria-current={active ? "page" : undefined}
            className={cn(
              "-mb-px border-b-2 px-3 py-2 text-sm font-medium",
              active ? "border-kumo-brand text-foreground" : "border-transparent text-muted-foreground hover:text-foreground",
            )}
          >
            {t.label}
          </Link>
        );
      })}
    </nav>
  );
}

import { ViewTransition } from "react";

// A template remounts on every navigation, so its content exits and the next page's enters
// within the same view transition: a quick fade out, then the new page rises in. Untyped
// updates (router.refresh, Suspense reveals) don't animate here. Browsers without the View
// Transitions API just swap pages.
export default function Template({ children }: { children: React.ReactNode }) {
  return (
    <ViewTransition enter="page-enter" exit="page-exit" default="none">
      <div className="flex flex-1 flex-col">{children}</div>
    </ViewTransition>
  );
}

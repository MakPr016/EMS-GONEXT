import { requireUser } from "@/lib/require-user";

// Request-time only, and blocking: the guard runs before anything streams (plan R4 §1.5a).
export const instant = false;

export default async function MyLayout({ children }: LayoutProps<"/my">) {
  await requireUser("/my/account", { allowWithoutTOTP: true });
  return <main className="mx-auto w-full max-w-3xl flex-1 px-6 py-12">{children}</main>;
}

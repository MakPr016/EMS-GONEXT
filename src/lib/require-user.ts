import "server-only";
import { connection } from "next/server";
import { redirect } from "next/navigation";
import type { User } from "@/lib/api";
import { serverApi } from "@/lib/server-api";

/**
 * Request-time guard for signed-in areas (layouts set `instant = false`). The Go proxy has
 * already checked the access token; this loads the user and handles the cases the proxy can't:
 * an expired token (→ login, which refreshes silently) and a super-admin without TOTP.
 */
export async function requireUser(nextPath: string, opts: { allowWithoutTOTP?: boolean } = {}): Promise<User> {
  await connection();
  const r = await serverApi<{ user: User }>("/api/auth/me");
  if (!r.ok) redirect(`/login?next=${encodeURIComponent(nextPath)}`);
  const user = r.data.user;
  if (user.totpRequired && !user.totpEnabled && !opts.allowWithoutTOTP) redirect("/my/account?setup=2fa");
  return user;
}

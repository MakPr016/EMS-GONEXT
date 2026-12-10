import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  /* config options here */
  cacheComponents: true,
  partialPrefetching: true,
  experimental: { goRoutes: true, agentUpgrade : false },
  // Permissions-Policy: the camera is off everywhere except the check-in scanner. Order
  // matters: when several entries match a path, the later one wins, so the override comes last.
  async headers() {
    const deny = "camera=(), microphone=(), geolocation=(), payment=(self)";
    return [
      { source: "/:path*", headers: [{ key: "Permissions-Policy", value: deny }] },
      {
        source: "/manage/events/:id/checkin",
        headers: [{ key: "Permissions-Policy", value: deny.replace("camera=()", "camera=(self)") }],
      },
    ];
  },
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
};

export default nextConfig;

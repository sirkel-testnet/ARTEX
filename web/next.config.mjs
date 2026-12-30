import { fileURLToPath } from "node:url";

// Static export: `NEXT_EXPORT=1 next build` outputs a static directory to web/out, which can be placed directly in
// the nginx web root. Development (next dev) leaves this variable unset, preserving /api proxying and hot reload.
const isExport = process.env.NEXT_EXPORT === "1";

/** @type {import('next').NextConfig} */
const nextConfig = {
  // Prevent a parent-directory lockfile from affecting root inference and asset path generation.
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  reactCompiler: true,
  // Allow access to dev resources (HMR) from LAN IPs; adjust as needed.
  // During development, allow any IPv4 source to access /_next/* and HMR (unaffected by LAN IP changes).
  // Note: for security, Next disallows a bare "*"; use segmented wildcards. "*.*.*.*" matches any IPv4 address.
  allowedDevOrigins: ["*.*.*.*"],
  compiler: {
    removeConsole: process.env.NODE_ENV === "production",
  },
  ...(isExport
    ? {
        // Static export: no Node runtime; images are not optimized; each route outputs <route>/index.html.
        output: "export",
        images: { unoptimized: true },
        trailingSlash: true,
      }
    : {
        // Development: proxy /api/* to the Go backend (default :8787; override with AUTOPENTEST_API).
        async rewrites() {
          const backend = process.env.AUTOPENTEST_API ?? "http://localhost:8787";
          return [{ source: "/api/:path*", destination: `${backend}/api/:path*` }];
        },
      }),
};

export default nextConfig;

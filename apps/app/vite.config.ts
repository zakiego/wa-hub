import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The dashboard: built into apps/app/dist, served by the Go app under /app
// (apps/server/internal/httpapi, WA_HUB_WEB_DIR). In dev, /app/api goes to
// `pnpm dev:server` on 127.0.0.1:4829 (README, Develop).
export default defineConfig({
  root: fileURLToPath(new URL(".", import.meta.url)),
  base: "/app/",
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    // React changes less often than the app, so it gets a chunk of its own that stay cached across deploys.
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            { name: "react", test: /node_modules[\\/](react|react-dom|scheduler)[\\/]/, priority: 3 },
          ],
        },
      },
    },
  },
  server: {
    port: 5829,
    proxy: { "/app/api": `http://127.0.0.1:${process.env.WA_HUB_API_PORT ?? 4829}` },
  },
});

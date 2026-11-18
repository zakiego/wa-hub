import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The dashboard: built into web/dist, served by Hono under /app (src/api/app.ts).
export default defineConfig({
  root: fileURLToPath(new URL(".", import.meta.url)),
  base: "/app/",
  plugins: [react(), tailwindcss()],
  build: { outDir: "dist", emptyOutDir: true },
  server: {
    port: 5829,
    proxy: { "/app/api": `http://127.0.0.1:${process.env.WA_HUB_API_PORT ?? 4829}` },
  },
});

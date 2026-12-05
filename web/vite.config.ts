import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

declare const process: { env: Record<string, string | undefined> };

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": "/src" } },
  build: { outDir: "dist", emptyOutDir: true },
  // `npm run dev` talks to a console on localhost:8080 (e.g. kubectl port-forward).
  // Playwright sets AMBIT_NO_API_PROXY: its mocked specs must never reach localhost:8080.
  server: { proxy: process.env.AMBIT_NO_API_PROXY ? undefined : { "/api": "http://localhost:8080", "/auth": "http://localhost:8080" } },
});

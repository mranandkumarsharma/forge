import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// In development, run `forge dashboard --port 7777 --no-open` and open the
// Vite URL with the printed #token=... fragment appended. The proxy rewrites
// the Host header (changeOrigin) so Forge's Host check accepts it.
const forgeAPI = process.env.FORGE_API ?? "http://127.0.0.1:7777";

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "../internal/webui/dist",
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    host: "127.0.0.1",
    proxy: { "/api": { target: forgeAPI, changeOrigin: true } },
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test-setup.ts"],
  },
});

/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";

// The development server needs its reload socket, the inline refresh
// preamble and inline styles, which is how it serves CSS. Only the local dev page gets these; a build keeps index.html as is.
function devPolicy(): Plugin {
  return {
    name: "dev-policy",
    apply: "serve",
    transformIndexHtml: (html) =>
      html
        .replace("script-src 'self'", "script-src 'self' 'unsafe-inline'")
        .replace("style-src 'self'", "style-src 'self' 'unsafe-inline'")
        .replace("connect-src 'self'", "connect-src 'self' ws://127.0.0.1:1420"),
  };
}

// The native side loads the window from this port in development and
// from dist in a build, so both are fixed.
// The sample mode builds the window with the sample inside, for trying it
// in a browser from a fixed copy; it goes to its own folder, never to the
// dist the native side embeds.
export default defineConfig(({ mode }) => ({
  plugins: [react(), devPolicy()],
  clearScreen: false,
  server: { port: 1420, strictPort: true, host: "127.0.0.1" },
  preview: { port: 1421, strictPort: true, host: "127.0.0.1" },
  build: { outDir: mode === "sample" ? "dist-sample" : "dist", emptyOutDir: true, target: "es2022" },
  test: { environment: "node", include: ["src/**/*.test.ts", "src/**/*.test.tsx"] },
}));

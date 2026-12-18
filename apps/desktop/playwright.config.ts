import { defineConfig } from "@playwright/test";

// The guard's tests in a real WebKit, against the sample build, which has
// stand-in answers that send nothing. `pnpm webkit` builds and runs them;
// `pnpm webkit:matrix` runs them again with each rule switched off.
const port = Number(process.env.GUARD_PORT ?? 1431);

export default defineConfig({
  testDir: "webkit",
  // One at a time: the tests measure real time.
  workers: 1,
  fullyParallel: false,
  retries: 0,
  timeout: 20_000,
  expect: { timeout: 5000 },
  reporter: process.env.GUARD_REPORT ? [["json", { outputFile: process.env.GUARD_REPORT }]] : [["list"]],
  use: { browserName: "webkit", actionTimeout: 5000, baseURL: `http://127.0.0.1:${port}`, viewport: { width: 1280, height: 800 } },
  webServer: {
    command: `pnpm exec vite preview --mode sample --port ${port} --strictPort`,
    url: `http://127.0.0.1:${port}`,
    reuseExistingServer: false,
    timeout: 30_000,
  },
});

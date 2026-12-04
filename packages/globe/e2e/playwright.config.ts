import { defineConfig } from "@playwright/test";
import { chromiumArgs } from "../scripts/lib/harness.mjs";

/**
 * Smoke tests against the development harness. The harness is started on a
 * free port by the global setup. Headless Chromium has no GPU, so WebGL runs
 * on SwiftShader; the "no-webgl" project switches WebGL off entirely.
 */
export default defineConfig({
  testDir: ".",
  globalSetup: "./global-setup.ts",
  timeout: 120_000,
  expect: { timeout: 30_000 },
  workers: 1,
  reporter: [["list"]],
  outputDir: "../test-results",
  use: {
    viewport: { width: 1280, height: 800 },
    reducedMotion: "reduce",
  },
  projects: [
    { name: "webgl", testMatch: /globe\.spec\.ts/, use: { launchOptions: { args: chromiumArgs("swiftshader") } } },
    { name: "no-webgl", testMatch: /fallback\.spec\.ts/, use: { launchOptions: { args: chromiumArgs("none") } } },
  ],
});

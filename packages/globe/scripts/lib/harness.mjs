// Shared by the screenshot and measurement scripts: starts the Vite harness
// on a free port and opens headless Chromium with WebGL.
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import { createServer } from "vite";

export const packageDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");

export async function startHarness() {
  const server = await createServer({
    configFile: path.join(packageDir, "harness/vite.config.ts"),
    server: { port: 0, strictPort: false, host: "127.0.0.1" },
    logLevel: "error",
  });
  await server.listen();
  const address = server.httpServer.address();
  return { url: `http://127.0.0.1:${address.port}`, close: () => server.close() };
}

/**
 * Headless Chromium has no GPU by default. "swiftshader" renders WebGL in
 * software (works everywhere, slow), "gpu" asks ANGLE for the real adapter.
 */
export function chromiumArgs(renderer = "swiftshader") {
  if (renderer === "gpu") return ["--use-angle=d3d11", "--enable-gpu", "--ignore-gpu-blocklist", "--enable-unsafe-webgpu"];
  if (renderer === "none") return ["--disable-gpu", "--disable-3d-apis"];
  return ["--use-gl=angle", "--use-angle=swiftshader", "--enable-unsafe-swiftshader", "--ignore-gpu-blocklist"];
}

export async function launch(renderer = "swiftshader") {
  return chromium.launch({ args: chromiumArgs(renderer) });
}

/** Waits until the globe has drawn with textures and the borders are loaded. */
export async function waitForGlobe(page, { settle = 1200 } = {}) {
  await page.waitForSelector('[data-globe-ready="true"]', { timeout: 60_000 });
  await page.waitForFunction(() => window.__harness?.data !== undefined || new URLSearchParams(location.search).get("data") === "loading", null, { timeout: 60_000 });
  // The 2D map and the low tier stay at 1:110m (177 countries); the others
  // switch to 1:50m (241) once it has loaded.
  await page
    .waitForFunction(
      () => {
        const renderer = window.__harness?.renderer();
        const detailed = renderer?.profile
          ? renderer.profile.geo !== "110m"
          : new URLSearchParams(location.search).get("quality") !== "low" && !matchMedia("(pointer: coarse)").matches;
        const wanted = detailed ? 200 : 150;
        return renderer?.world?.countries.length > wanted;
      },
      null,
      { timeout: 90_000 },
    )
    .catch(() => undefined);
  await page.waitForTimeout(settle);
}

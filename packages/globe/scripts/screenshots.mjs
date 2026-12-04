#!/usr/bin/env node
// Takes the review screenshots of the harness.
//
//   node scripts/screenshots.mjs                 all shots into .cache/shots
//   node scripts/screenshots.mjs europe night    only shots whose name contains a word
//   node scripts/screenshots.mjs --out <dir>     another output directory
//   node scripts/screenshots.mjs --gpu           use the real GPU instead of SwiftShader
import { mkdir } from "node:fs/promises";
import path from "node:path";
import { launch, packageDir, startHarness, waitForGlobe } from "./lib/harness.mjs";

const args = process.argv.slice(2);
const outIndex = args.indexOf("--out");
const outDir = path.resolve(outIndex >= 0 ? args[outIndex + 1] : path.join(packageDir, ".cache/shots"));
const useGpu = args.includes("--gpu");
const filters = args.filter((arg, index) => !arg.startsWith("--") && (outIndex < 0 || index !== outIndex + 1));

const DESKTOP = { width: 1920, height: 1080 };
const LAPTOP = { width: 1440, height: 900 };
const TABLET = { width: 820, height: 1180 };
const PHONE = { width: 390, height: 844 };
const NOON = "2026-06-21T12:00:00Z";

/** name, viewport, query string, optional steps on the page */
const SHOTS = [
  ["europe-africa-1920", DESKTOP, `ui=0&view=28,12,2.4&time=${NOON}`],
  ["europe-africa-1440", LAPTOP, `ui=0&view=28,12,2.4&time=${NOON}`],
  ["europe-africa-820", TABLET, `ui=0&view=28,12,2.4&time=${NOON}`],
  ["europe-africa-390", PHONE, `ui=0&view=28,12,2.4&time=${NOON}`],
  ["pacific-1920", DESKTOP, `ui=0&view=5,-165,2.4&time=2026-06-21T23:00:00Z`],
  ["pacific-1440", LAPTOP, `ui=0&view=5,-165,2.4&time=2026-06-21T23:00:00Z`],
  ["night-side-1920", DESKTOP, `ui=0&view=35,15,2.4&time=2026-12-21T23:30:00Z`],
  ["night-side-390", PHONE, `ui=0&view=35,15,2.4&time=2026-12-21T23:30:00Z`],
  ["terminator-1440", LAPTOP, `ui=0&view=38,20,2.4&time=2026-03-20T17:10:00Z`],
  ["europe-dense-1920", DESKTOP, `ui=0&view=49.5,9,0.42&time=${NOON}&layers=nodes,anchors,facilities,incidents,links,daynight`],
  ["europe-dense-1440", LAPTOP, `ui=0&view=49.5,9,0.42&time=${NOON}&layers=nodes,anchors,facilities,incidents,links,daynight`],
  ["europe-dense-390", PHONE, `ui=0&view=49.5,9,0.42&time=${NOON}&layers=nodes,anchors,facilities,incidents,links,daynight`],
  ["benelux-close-1440", LAPTOP, `ui=0&view=51.2,5.2,0.14&time=${NOON}&layers=nodes,anchors,facilities,targets,incidents,links,daynight`],
  ["incident-selected-1440", LAPTOP, `ui=0&view=38,33,1.1&time=${NOON}&select=incident:inc-0`],
  ["incident-selected-390", PHONE, `ui=0&view=38,33,1.3&time=${NOON}&select=incident:inc-0`],
  ["layer-menu-1440", LAPTOP, `ui=0&view=28,12,2.4&time=${NOON}`, async (page) => page.getByRole("button", { name: "Layers" }).click()],
  ["layer-menu-390", PHONE, `ui=0&view=28,12,2.4&time=${NOON}`, async (page) => page.getByRole("button", { name: "Layers" }).click()],
  ["data-look-1440", LAPTOP, `ui=0&view=28,12,2.4&time=${NOON}&layers=nodes,anchors,incidents,links`],
  ...["health", "latency", "loss", "ipv6", "dns", "coverage"].map((key) => [`choropleth-${key}-1440`, LAPTOP, `ui=0&view=28,12,2.4&time=${NOON}&choropleth=${key}&layers=incidents,daynight`]),
  ["choropleth-health-close-1440", LAPTOP, `ui=0&view=47,12,0.5&time=${NOON}&choropleth=health&layers=nodes,incidents,daynight`],
  ["map2d-1920", DESKTOP, `ui=0&mode=2d&time=${NOON}`],
  ["map2d-1440", LAPTOP, `ui=0&mode=2d&time=${NOON}`],
  ["map2d-820", TABLET, `ui=0&mode=2d&time=${NOON}`],
  ["map2d-390", PHONE, `ui=0&mode=2d&time=${NOON}`],
  ["map2d-health-1440", LAPTOP, `ui=0&mode=2d&time=${NOON}&choropleth=health`],
  ["map2d-europe-1440", LAPTOP, `ui=0&mode=2d&time=${NOON}&view=49,10,0.3&layers=nodes,anchors,facilities,incidents,links,daynight`],
  ["empty-1440", LAPTOP, `ui=0&data=empty&time=${NOON}`],
  ["harness-panel-1440", LAPTOP, `time=${NOON}`],
];

const selected = filters.length === 0 ? SHOTS : SHOTS.filter(([name]) => filters.some((word) => name.includes(word)));
await mkdir(outDir, { recursive: true });
const harness = await startHarness();
const browser = await launch(useGpu ? "gpu" : "swiftshader");
try {
  for (const [name, viewport, query, steps] of selected) {
    const context = await browser.newContext({ viewport, deviceScaleFactor: viewport.width < 900 ? 2 : 1, hasTouch: viewport.width < 900, reducedMotion: "reduce" });
    const page = await context.newPage();
    page.on("pageerror", (error) => console.error(`[${name}] ${error.message}`));
    page.on("console", (message) => {
      // SwiftShader reports every texture upload as a "GPU stall"; that is noise here.
      if ((message.type() === "error" || message.type() === "warning") && !message.text().includes("GL Driver Message")) console.log(`[${name}] ${message.text()}`);
    });
    // SwiftShader would get the low tier from "auto". Ask for the tier a real
    // device of this size gets, so the screenshots show what visitors see.
    const quality = viewport.width >= 1200 ? "high" : viewport.width >= 600 ? "medium" : "low";
    await page.goto(`${harness.url}/?${query}${query.includes("quality=") ? "" : `&quality=${quality}`}`);
    await waitForGlobe(page);
    if (steps) {
      await steps(page);
      await page.waitForTimeout(300);
    }
    const file = path.join(outDir, `${name}.png`);
    await page.screenshot({ path: file });
    console.log(file);
    await context.close();
  }
} finally {
  await browser.close();
  await harness.close();
}
// Vite keeps file watchers alive for a while after close().
process.exit(0);

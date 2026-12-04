#!/usr/bin/env node
// Measures the frame rate of the globe in headless Chromium.
//
//   node scripts/measure-perf.mjs                 real GPU through ANGLE (D3D11 on Windows)
//   node scripts/measure-perf.mjs --swiftshader   software rendering
//   node scripts/measure-perf.mjs --json          machine readable
//   node scripts/measure-perf.mjs --size 2560x1440 --quality high --seconds 6
//
// Defaults: 2560x1440 and quality "high" on the GPU, 1440x900 and quality
// "low" in software (the tier the globe picks by itself for SwiftShader).
//
// Load: the development fixture with 5,000 cells, 500 facilities, 50
// incidents and 300 links, every mark layer switched on. The globe is put
// into continuous mode (it normally draws on demand) and Chromium's frame
// rate limit is lifted, so the numbers show what the renderer can do, not
// what the display asks for. Each scenario runs for a few seconds; frame
// times are the intervals between requestAnimationFrame callbacks.
import { chromium } from "@playwright/test";
import { chromiumArgs, startHarness, waitForGlobe } from "./lib/harness.mjs";

const args = process.argv.slice(2);
const option = (name, fallback) => (args.includes(name) ? args[args.indexOf(name) + 1] : fallback);
const software = args.includes("--swiftshader");
const json = args.includes("--json");
const [width, height] = option("--size", software ? "1440x900" : "2560x1440").split("x").map(Number);
const quality = option("--quality", software ? "low" : "high");
const seconds = Number(option("--seconds", software ? "4" : "6"));

const LOAD = "cells=5000&facilities=500&incidents=50&links=300&layers=nodes,anchors,facilities,targets,incidents,links,bgp,daynight";
const SCENARIOS = [
  ["overview, rotating", `view=28,12,2.4&${LOAD}`, "rotate"],
  ["Europe close, panning", `view=49.5,9,0.42&${LOAD}`, "pan"],
  ["overview with choropleth, rotating", `view=28,12,2.4&${LOAD}&choropleth=latency`, "rotate"],
  ["2D map, panning", `mode=2d&view=30,10,1.2&${LOAD}`, "pan"],
];

const harness = await startHarness();
// Software rendering stays far below the display rate, and without the limit
// the page hardly answers the test driver any more.
const unlimited = software ? [] : ["--disable-frame-rate-limit", "--disable-gpu-vsync"];
const browser = await chromium.launch({
  args: [...chromiumArgs(software ? "swiftshader" : "gpu"), ...unlimited, "--disable-background-timer-throttling", "--disable-renderer-backgrounding"],
});
const version = browser.version();
const results = [];
let rendererName = "";
try {
  for (const [name, query, motion] of SCENARIOS) {
    process.stderr.write(`measuring: ${name}
`);
    const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1 });
    const page = await context.newPage();
    await page.goto(`${harness.url}/?ui=0&quality=${quality}&continuous=1&time=2026-06-21T12:00:00Z&${query}`);
    await waitForGlobe(page, { settle: 2500 });
    const result = await page.evaluate(
      async ({ seconds, motion }) => {
        const harness = window.__harness;
        const renderer = harness.renderer();
        const start = renderer.getView();
        const times = [];
        const cpu = [];
        let last = 0;
        const begin = performance.now();
        await new Promise((resolve) => {
          const frame = (now) => {
            if (last) times.push(now - last);
            last = now;
            cpu.push(renderer.stats.cpuMs);
            const t = (now - begin) / 1000;
            // Move the camera every frame, as a visitor dragging the globe would.
            if (motion === "rotate") renderer.flyTo({ lat: start.lat, lon: start.lon + t * 12, altitude: start.altitude }, { duration: 0 });
            else renderer.flyTo({ lat: start.lat + Math.sin(t) * 2, lon: start.lon + Math.cos(t) * 3, altitude: start.altitude }, { duration: 0 });
            if (t < seconds) requestAnimationFrame(frame);
            else resolve();
          };
          requestAnimationFrame(frame);
        });
        times.sort((a, b) => a - b);
        cpu.sort((a, b) => a - b);
        const at = (list, q) => list[Math.min(list.length - 1, Math.floor(list.length * q))];
        const mean = times.reduce((sum, value) => sum + value, 0) / times.length;
        return {
          frames: times.length,
          fps: 1000 / mean,
          frameMs: { mean, p50: at(times, 0.5), p95: at(times, 0.95), p99: at(times, 0.99), max: times[times.length - 1] },
          cpuMs: { p50: at(cpu, 0.5), p95: at(cpu, 0.95) },
          drawCalls: renderer.stats.calls,
          triangles: renderer.stats.triangles,
          marks: renderer.scene.marks.length,
          arcs: renderer.scene.arcs.length,
          rings: renderer.scene.rings.length,
          renderer: renderer.rendererName,
          cells: harness.data.cells.length,
          facilities: harness.data.facilities.length,
          incidents: harness.data.incidents.length,
          links: harness.data.links.length,
        };
      },
      { seconds, motion },
    );
    if (result.renderer !== "Canvas 2D") rendererName = result.renderer;
    results.push({ name, ...result });
    await context.close();
  }
} finally {
  await browser.close();
  await harness.close();
}

if (json) {
  console.log(JSON.stringify({ viewport: { width, height }, quality, chromium: version, renderer: rendererName, results }, null, 2));
} else {
  const r1 = (value) => value.toFixed(1);
  console.log(`Chromium ${version} headless, viewport ${width}x${height}, device pixel ratio 1, quality "${quality}"`);
  console.log(`Renderer: ${rendererName}`);
  const first = results[0];
  console.log(`Load: ${first.cells} cells, ${first.facilities} facilities, ${first.incidents} incidents, ${first.links} links\n`);
  console.log("| Scenario | fps | frame ms mean / p95 / p99 | main thread ms p50 / p95 | draw calls | triangles | marks |");
  console.log("| --- | ---: | ---: | ---: | ---: | ---: | ---: |");
  for (const item of results) {
    console.log(
      `| ${item.name} | ${r1(item.fps)} | ${r1(item.frameMs.mean)} / ${r1(item.frameMs.p95)} / ${r1(item.frameMs.p99)} | ${item.cpuMs.p50.toFixed(2)} / ${item.cpuMs.p95.toFixed(2)} | ${item.drawCalls} | ${item.triangles.toLocaleString("en")} | ${item.marks} |`,
    );
  }
}
process.exit(0);

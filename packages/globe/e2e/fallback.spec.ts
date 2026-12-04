import { expect, test } from "@playwright/test";
import { canvasPixels, openHarness } from "./support";

test("falls back to the 2D map when WebGL is not available", async ({ page }) => {
  expect(await page.evaluate(() => document.createElement("canvas").getContext("webgl2"))).toBeNull();
  await openHarness(page, "ui=0&time=2026-06-21T12:00:00Z", "2d");
  await expect(page.getByRole("img", { name: "Map of the observed Internet" })).toBeVisible();
  const stats = await canvasPixels(page);
  expect(stats.covered).toBeGreaterThan(0.2);
  expect(stats.mint).toBeGreaterThan(0.002);
  // There is nothing to switch to, and the visitor is told why this is a map.
  await expect(page.locator("[data-globe-switch]")).toHaveCount(0);
  await expect(page.getByText("3D view is not available")).toBeVisible();
});

test("the 2D map opens a card for a clicked incident", async ({ page }) => {
  await openHarness(page, "ui=0&time=2026-06-21T12:00:00Z&layers=incidents", "2d");
  const target = await page.evaluate(() => {
    interface Mark {
      ref: { type: string; id: string };
      lat: number;
      lon: number;
    }
    const harness = (window as unknown as { __harness: { renderer(): { scene: { marks: Mark[] }; project(lat: number, lon: number, height: number, out: number[]): boolean } } }).__harness;
    const renderer = harness.renderer();
    const mark = renderer.scene.marks.find((item) => item.ref.id === "inc-0")!;
    const out = [0, 0];
    renderer.project(mark.lat, mark.lon, 0, out);
    return { x: out[0]!, y: out[1]! };
  });
  await page.mouse.click(target.x, target.y);
  const card = page.locator("[data-globe-card]");
  await expect(card).toBeVisible();
  await expect(card).toContainText("NP-2026-000100");
  await expect(card.getByRole("link", { name: "Details" })).toHaveAttribute("href", /incidents/);
});

import { expect, test, type Page } from "@playwright/test";
import { canvasPixels, openHarness } from "./support";

const EUROPE = "ui=0&quality=low&view=49.5,9,0.42&time=2026-06-21T12:00:00Z";

interface Target {
  id: string;
  x: number;
  y: number;
}

/** A probe cell near the centre of the view with no other mark close to it. */
async function isolatedCell(page: Page): Promise<Target> {
  const target = await page.evaluate(() => {
    interface Mark {
      ref: { type: string; id: string };
      lat: number;
      lon: number;
    }
    const harness = (window as unknown as { __harness: { renderer(): { scene: { marks: Mark[] }; project(lat: number, lon: number, height: number, out: number[]): boolean } } }).__harness;
    const renderer = harness.renderer();
    const out = [0, 0];
    const placed = renderer.scene.marks
      .map((mark) => (renderer.project(mark.lat, mark.lon, 0, out) ? { ref: mark.ref, x: out[0]!, y: out[1]! } : null))
      .filter((mark): mark is { ref: Mark["ref"]; x: number; y: number } => mark !== null);
    const cx = window.innerWidth / 2;
    const cy = window.innerHeight / 2;
    const candidates = placed
      .filter((mark) => mark.ref.type === "cell" && Math.hypot(mark.x - cx, mark.y - cy) < 220)
      .filter((mark) => placed.every((other) => other === mark || Math.hypot(other.x - mark.x, other.y - mark.y) > 30));
    const best = candidates.sort((a, b) => Math.hypot(a.x - cx, a.y - cy) - Math.hypot(b.x - cx, b.y - cy))[0];
    return best ? { id: best.ref.id, x: best.x, y: best.y } : null;
  });
  if (!target) throw new Error("no isolated cell in view");
  return target;
}

test("draws the earth and the data", async ({ page }) => {
  await openHarness(page, "ui=0&quality=low&time=2026-06-21T12:00:00Z", "3d");
  const stats = await canvasPixels(page);
  // The globe covers roughly a third of a 1280 x 800 view and is not one flat color.
  expect(stats.covered).toBeGreaterThan(0.2);
  expect(stats.colors).toBeGreaterThan(200);
  // Node marks are on screen.
  expect(stats.mint).toBeGreaterThan(0.002);
  await expect(page.getByRole("img", { name: "Globe of the observed Internet" })).toBeVisible();
});

test("hovering a cell shows a tooltip, clicking it opens the card", async ({ page }) => {
  await openHarness(page, EUROPE, "3d");
  const target = await isolatedCell(page);

  await page.mouse.move(target.x, target.y);
  const tooltip = page.locator("[data-globe-tooltip]");
  await expect(tooltip).toBeVisible();
  await expect(tooltip).toContainText("Probe cell");

  await page.mouse.click(target.x, target.y);
  const card = page.locator("[data-globe-card]");
  await expect(card).toBeVisible();
  await expect(card).toContainText("Probe cell");
  await expect(card).toContainText("Nodes");
  expect(await page.evaluate(() => (window as unknown as { __harness: { selected: { type: string; id: string } | null } }).__harness.selected)).toMatchObject({ type: "cell", id: target.id });

  // Escape closes the card again.
  await page.locator("[data-globe-stage]").press("Escape");
  await expect(card).toBeHidden();
});

test("layers can be switched from the menu", async ({ page }) => {
  await openHarness(page, EUROPE, "3d");
  const marks = (): Promise<number> =>
    page.evaluate(() => (window as unknown as { __harness: { renderer(): { scene: { marks: unknown[] } } } }).__harness.renderer().scene.marks.length);
  const before = await marks();
  await page.getByRole("button", { name: "Layers" }).click();
  await page.getByRole("dialog", { name: "Layers" }).getByLabel("Probe cells").uncheck();
  await expect.poll(marks).toBeLessThan(before / 4);
  await page.getByRole("dialog", { name: "Layers" }).getByLabel("State").check();
  await expect(page.getByText("No data or insufficient data")).toBeHidden();
  await page.keyboard.press("Escape");
  await expect(page.getByText("No data or insufficient data")).toBeVisible();
});

test("the keyboard moves and zooms the view", async ({ page }) => {
  await openHarness(page, "ui=0&quality=low", "3d");
  const view = (): Promise<{ lat: number; lon: number; altitude: number }> =>
    page.evaluate(() => (window as unknown as { __harness: { globe: { getView(): { lat: number; lon: number; altitude: number } } } }).__harness.globe.getView());
  const start = await view();
  const stage = page.locator("[data-globe-stage]");
  await stage.focus();
  await stage.press("ArrowRight");
  await expect.poll(async () => (await view()).lon).not.toBe(start.lon);
  await stage.press("+");
  await expect.poll(async () => (await view()).altitude).toBeLessThan(start.altitude);
});

test("the visitor can switch to the 2D map and back", async ({ page }) => {
  await openHarness(page, "ui=0&quality=low", "3d");
  await page.locator("[data-globe-switch]").click();
  await expect(page.locator('[data-globe-mode="2d"][data-globe-ready="true"]')).toBeVisible();
  await page.locator("[data-globe-switch]").click();
  await expect(page.locator('[data-globe-mode="3d"][data-globe-ready="true"]')).toBeVisible();
});

test("survives a lost WebGL context", async ({ page }) => {
  await openHarness(page, "ui=0&quality=low&time=2026-06-21T12:00:00Z", "3d");
  const frames = (): Promise<number> =>
    page.evaluate(() => (window as unknown as { __harness: { renderer(): { stats: { frames: number } } } }).__harness.renderer().stats.frames);
  await page.evaluate(() => (window as unknown as { __harness: { loseContext(): void } }).__harness.loseContext());
  await page.waitForTimeout(300);
  const lost = await frames();
  await page.evaluate(() => (window as unknown as { __harness: { restoreContext(): void } }).__harness.restoreContext());
  await expect.poll(frames).toBeGreaterThan(lost);
  await page.waitForTimeout(500);
  const stats = await canvasPixels(page);
  expect(stats.covered).toBeGreaterThan(0.2);
  expect(stats.mint).toBeGreaterThan(0.002);
});

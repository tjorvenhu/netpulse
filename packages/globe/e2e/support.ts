import { expect, type Locator, type Page } from "@playwright/test";
import sharp from "sharp";

export function harnessUrl(query: string): string {
  const base = process.env["GLOBE_HARNESS_URL"];
  if (!base) throw new Error("GLOBE_HARNESS_URL is not set; the global setup did not run");
  return `${base}/?${query}`;
}

export async function openHarness(page: Page, query: string, mode: "3d" | "2d"): Promise<Locator> {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto(harnessUrl(query));
  const root = page.locator(`[data-globe-mode="${mode}"][data-globe-ready="true"]`);
  await expect(root).toBeVisible({ timeout: 60_000 });
  await page.waitForFunction(() => {
    const harness = (window as unknown as { __harness?: { data?: unknown; renderer(): { world?: unknown; scene: { marks: unknown[] } } | null } }).__harness;
    return harness?.data !== undefined && Boolean(harness.renderer()?.world) && (harness.renderer()?.scene.marks.length ?? 0) > 0;
  });
  // Textures and the fade-in of the data layers.
  await page.waitForTimeout(800);
  expect(errors).toEqual([]);
  return root;
}

export interface PixelStats {
  /** Share of pixels that differ clearly from the background in the corner. */
  covered: number;
  /** Number of distinct colors after coarse quantisation. */
  colors: number;
  /** Share of pixels in the color family of the node marks (mint). */
  mint: number;
}

/** Looks at the pixels the canvas put on screen. */
export async function canvasPixels(page: Page): Promise<PixelStats> {
  const png = await page.locator("canvas").first().screenshot();
  const { data, info } = await sharp(png).removeAlpha().raw().toBuffer({ resolveWithObject: true });
  const background = [data[0]!, data[1]!, data[2]!];
  const seen = new Set<number>();
  let covered = 0;
  let mint = 0;
  const pixels = info.width * info.height;
  for (let i = 0; i < data.length; i += 3) {
    const r = data[i]!;
    const g = data[i + 1]!;
    const b = data[i + 2]!;
    if (Math.abs(r - background[0]!) + Math.abs(g - background[1]!) + Math.abs(b - background[2]!) > 24) covered++;
    if (g > 170 && g - r > 60 && g - b > 20) mint++;
    seen.add(((r >> 3) << 10) | ((g >> 3) << 5) | (b >> 3));
  }
  return { covered: covered / pixels, colors: seen.size, mint: mint / pixels };
}

import path from "node:path";
import { fileURLToPath } from "node:url";
import sharp from "sharp";
import { describe, expect, it } from "vitest";

const assets = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../assets");

// The aux texture is 0 over water and at least 48/255 over land (see
// scripts/build-textures.mjs). Water points sit on the parallels where an
// unclipped antimeridian ring once painted bands of land across the ocean.
const WATER: [string, number, number][] = [
  ["Norwegian Sea", 68, 0],
  ["Greenland Sea", 71.6, -10],
  ["North Pacific", 66.5, -170],
  ["Bering Sea", 60, 178],
  ["Central Pacific", 0, -150],
  ["Southern Ocean", -60, 60],
];
const LAND: [string, number, number][] = [
  ["Chukotka east of 180", 66, -175],
  ["Chukotka west of 180", 66, 175],
  ["Antarctica", -85, 120],
  ["Sahara", 23, 10],
  ["Greenland", 75, -40],
  ["Fiji, Viti Levu", -17.8, 178],
];

describe.each(["2k", "4k"])("water mask %s", (tier) => {
  const image = sharp(path.join(assets, `earth-aux-${tier}.webp`)).greyscale().raw().toBuffer({ resolveWithObject: true });
  const sample = async (lat: number, lon: number): Promise<number> => {
    const { data, info } = await image;
    const x = Math.min(info.width - 1, Math.round(((lon + 180) / 360) * info.width));
    const y = Math.min(info.height - 1, Math.round(((90 - lat) / 180) * info.height));
    return data[y * info.width + x]!;
  };

  it.each(WATER)("%s is water", async (_name, lat, lon) => {
    expect(await sample(lat, lon)).toBeLessThan(13);
  });

  it.each(LAND)("%s is land", async (_name, lat, lon) => {
    expect(await sample(lat, lon)).toBeGreaterThan(38);
  });
});

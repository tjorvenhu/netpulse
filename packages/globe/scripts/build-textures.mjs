#!/usr/bin/env node
// Builds the earth textures in assets/ from the NASA sources in .cache/sources.
//
//   earth-day-{2k,4k,8k}.webp    Blue Marble Next Generation, July 2004, color
//   earth-night-{2k,4k,8k}.webp  Black Marble 2016, reduced to a light mask (gray)
//   earth-aux-{2k,4k}.webp       gray: 0 = water, 48..255 = land with elevation
//
// The aux texture carries two things in one channel so that the shader needs a
// single lookup for the water mask and the relief: the land mask comes from
// Natural Earth 1:50m (the same coastline the borders use), the elevation
// from the GEBCO based topography of the Blue Marble set.
import { mkdir, stat, readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";
import sharp from "sharp";
import { feature } from "topojson-client";
import { sourceDir } from "./fetch-sources.mjs";

const require = createRequire(import.meta.url);
const outDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../assets");
const open = (file) => sharp(path.join(sourceDir, file), { limitInputPixels: false });

const TIERS = { "2k": [2048, 1024], "4k": [4096, 2048], "8k": [8192, 4096] };
const LAND_FLOOR = 48;

async function report(file) {
  const info = await stat(file);
  process.stdout.write(`${path.basename(file).padEnd(24)} ${(info.size / 1024).toFixed(0).padStart(6)} KB\n`);
}

async function buildDay() {
  const quality = { "2k": 80, "4k": 76, "8k": 70 };
  for (const [tier, [width, height]] of Object.entries(TIERS)) {
    const file = path.join(outDir, `earth-day-${tier}.webp`);
    await open("bmng-200407-21600.jpg")
      .resize(width, height, { kernel: "lanczos3", fit: "fill" })
      .webp({ quality: quality[tier], effort: 6, smartSubsample: true })
      .toFile(file);
    await report(file);
  }
}

// Black Marble shows city lights on a dark blue rendering of land, ice and
// ocean. The background is blue (B well above R), lights are neutral to warm.
// min(R,G) - k*B removes the background including the ice sheets and keeps
// the lights; the result is rescaled so that white stays white.
function lightMask(rgb, pixels) {
  const out = Buffer.allocUnsafe(pixels);
  const k = 0.62;
  const scale = 1 / (1 - k);
  for (let i = 0, j = 0; i < pixels; i++, j += 3) {
    const warm = Math.min(rgb[j], rgb[j + 1]) - k * rgb[j + 2];
    out[i] = warm <= 0 ? 0 : Math.min(255, Math.round(warm * scale));
  }
  return out;
}

async function buildNight() {
  const [width, height] = TIERS["8k"];
  const { data } = await open("blackmarble-2016-3km.jpg")
    .resize(width, height, { kernel: "lanczos3", fit: "fill" })
    .raw()
    .toBuffer({ resolveWithObject: true });
  const mask = lightMask(data, width * height);
  // Downsampling averages small lights away. A gain per tier keeps the
  // overall impression comparable between tiers.
  const gain = { "8k": 1, "4k": 1.2, "2k": 1.45 };
  const quality = { "8k": 62, "4k": 68, "2k": 74 };
  for (const [tier, [w, h]] of Object.entries(TIERS)) {
    const file = path.join(outDir, `earth-night-${tier}.webp`);
    await sharp(mask, { raw: { width, height, channels: 1 }, limitInputPixels: false })
      .resize(w, h, { kernel: "lanczos3", fit: "fill" })
      .linear(gain[tier], 0)
      .webp({ quality: quality[tier], effort: 6 })
      .toFile(file);
    await report(file);
  }
}

function landSvg(width, height) {
  const topology = require("world-atlas/land-50m.json");
  const land = feature(topology, topology.objects.land);
  const parts = [];
  const x = (lon) => (((lon + 180) / 360) * width).toFixed(2);
  const y = (lat) => (((90 - lat) / 180) * height).toFixed(2);
  const geometries = land.type === "FeatureCollection" ? land.features.map((f) => f.geometry) : [land.geometry];
  for (const geometry of geometries) {
    const polygons = geometry.type === "Polygon" ? [geometry.coordinates] : geometry.coordinates;
    for (const polygon of polygons) {
      for (const ring of polygon) {
        parts.push("M" + ring.map(([lon, lat]) => `${x(lon)} ${y(lat)}`).join("L") + "Z");
      }
    }
  }
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}"><rect width="100%" height="100%" fill="#000"/><path fill="#fff" fill-rule="evenodd" d="${parts.join("")}"/></svg>`;
}

async function buildAux() {
  for (const tier of ["2k", "4k"]) {
    const [width, height] = TIERS[tier];
    const elevation = await open("gebco-elev-21600.jpg")
      .resize(width, height, { kernel: "lanczos3", fit: "fill" })
      .greyscale()
      .blur(0.6)
      .raw()
      .toBuffer();
    const land = await sharp(Buffer.from(landSvg(width, height)), { limitInputPixels: false, unlimited: true })
      .resize(width, height, { fit: "fill" })
      .greyscale()
      .raw()
      .toBuffer();
    const out = Buffer.allocUnsafe(width * height);
    const span = 255 - LAND_FLOOR;
    for (let i = 0; i < out.length; i++) {
      const isLand = land[i] / 255;
      out[i] = Math.round(isLand * (LAND_FLOOR + (elevation[i] / 255) * span));
    }
    const file = path.join(outDir, `earth-aux-${tier}.webp`);
    await sharp(out, { raw: { width, height, channels: 1 } })
      .webp({ quality: tier === "2k" ? 82 : 78, effort: 6 })
      .toFile(file);
    await report(file);
  }
}

async function main() {
  await mkdir(outDir, { recursive: true });
  for (const file of ["bmng-200407-21600.jpg", "gebco-elev-21600.jpg", "blackmarble-2016-3km.jpg"]) {
    await readFile(path.join(sourceDir, file), { flag: "r" }).then(
      () => undefined,
      () => {
        throw new Error(`${file} is missing. Run "pnpm assets:fetch" first.`);
      },
    );
  }
  const only = process.argv[2];
  if (!only || only === "day") await buildDay();
  if (!only || only === "night") await buildNight();
  if (!only || only === "aux") await buildAux();
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});

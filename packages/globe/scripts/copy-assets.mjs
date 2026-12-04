#!/usr/bin/env node
// Copies the earth textures and country geometry to where the host app
// serves static files. The globe loads them from `assetBaseUrl` (default
// "/globe"), so for a Next.js app the target is `public/globe`:
//
//   node node_modules/@netpulse/globe/scripts/copy-assets.mjs public/globe
//
// Files that are already there with the same size and time are left alone.
import { copyFile, mkdir, readdir, stat, utimes } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const source = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../assets");
const target = path.resolve(process.argv[2] ?? "public/globe");

await mkdir(target, { recursive: true });
let copied = 0;
let bytes = 0;
for (const name of await readdir(source)) {
  if (!/\.(webp|json)$/.test(name)) continue;
  const from = path.join(source, name);
  const to = path.join(target, name);
  const info = await stat(from);
  bytes += info.size;
  const existing = await stat(to).catch(() => null);
  if (existing && existing.size === info.size && Math.abs(existing.mtimeMs - info.mtimeMs) < 2000) continue;
  await copyFile(from, to);
  await utimes(to, info.atime, info.mtime);
  copied++;
}
console.log(`globe assets: ${copied} file(s) copied to ${target} (${(bytes / 1024 / 1024).toFixed(1)} MB in total)`);

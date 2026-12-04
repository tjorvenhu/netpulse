#!/usr/bin/env node
// Downloads the NASA source images into .cache/sources (not committed).
// The processed textures in assets/ are committed, so this is only needed to
// rebuild them. Sources, credits and license: NOTICE.md.
import { createWriteStream } from "node:fs";
import { mkdir, stat } from "node:fs/promises";
import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { pipeline } from "node:stream/promises";
import { Readable } from "node:stream";
import { fileURLToPath } from "node:url";
import path from "node:path";

const BASE = "https://assets.science.nasa.gov/content/dam/science/esd/eo/images";

export const SOURCES = [
  {
    file: "bmng-200407-21600.jpg",
    url: `${BASE}/bmng/bmng-topography-bathymetry/july/world.topo.bathy.200407.3x21600x10800.jpg`,
    sha256: "d225f1f35a6448a4d1d8f6de6e48f3433e470085b70a35800e64f384f269a7b0",
  },
  {
    file: "gebco-elev-21600.jpg",
    url: `${BASE}/bmng/topography/gebco_08_rev_elev_21600x10800.jpg`,
    sha256: "aeecb1d0ae367f836e95f5fec8edcacf37df423f07f9ecaa1739debab8985b58",
  },
  {
    file: "blackmarble-2016-3km.jpg",
    url: `${BASE}/imagerecords/144000/144898/BlackMarble_2016_3km.jpg`,
    sha256: "230aac448ae68c358be433dd518888cccb3a85ccf66f7b44326441c324ad6725",
  },
];

export const sourceDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../.cache/sources");

async function sha256(file) {
  const hash = createHash("sha256");
  await pipeline(createReadStream(file), hash);
  return hash.digest("hex");
}

async function main() {
  await mkdir(sourceDir, { recursive: true });
  for (const source of SOURCES) {
    const target = path.join(sourceDir, source.file);
    const exists = await stat(target).then(() => true, () => false);
    if (!exists) {
      process.stdout.write(`fetch ${source.url}\n`);
      const response = await fetch(source.url);
      if (!response.ok || !response.body) throw new Error(`${source.url}: HTTP ${response.status}`);
      await pipeline(Readable.fromWeb(response.body), createWriteStream(target));
    }
    const digest = await sha256(target);
    if (digest !== source.sha256) {
      throw new Error(`${source.file}: checksum ${digest} does not match the recorded ${source.sha256}`);
    }
    process.stdout.write(`ok    ${source.file}\n`);
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main().catch((error) => {
    console.error(error);
    process.exit(1);
  });
}

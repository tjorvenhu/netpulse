#!/usr/bin/env node
// Builds assets/countries-{110m,50m}.json from world-atlas (Natural Earth,
// public domain). The topology is kept as is; each country gets its ISO
// 3166-1 alpha-2 code so that API data (CountryState.code) can be joined.
import { mkdir, writeFile, stat } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const countries = require("i18n-iso-countries");
const outDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../assets");

// Features without an ISO numeric id in Natural Earth. Kosovo uses the
// user-assigned code XK, which is what the API reports as well. The others
// have no code and can never be joined with data.
const BY_NAME = { Kosovo: "XK" };

function build(resolution) {
  const topology = structuredClone(require(`world-atlas/countries-${resolution}.json`));
  const geometries = topology.objects.countries.geometries;
  let withCode = 0;
  for (const geometry of geometries) {
    const name = geometry.properties?.name ?? "";
    const a2 = (geometry.id && countries.numericToAlpha2(String(geometry.id).padStart(3, "0"))) || BY_NAME[name] || null;
    if (a2) withCode++;
    geometry.properties = { a2, name };
    delete geometry.id;
  }
  delete topology.objects.land;
  return { topology, total: geometries.length, withCode };
}

await mkdir(outDir, { recursive: true });
for (const resolution of ["110m", "50m"]) {
  const { topology, total, withCode } = build(resolution);
  const file = path.join(outDir, `countries-${resolution}.json`);
  await writeFile(file, JSON.stringify(topology));
  const info = await stat(file);
  process.stdout.write(`countries-${resolution}.json ${(info.size / 1024).toFixed(0)} KB, ${withCode} of ${total} with ISO code\n`);
}

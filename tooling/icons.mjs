/**
 * Generates the icons of both apps from the pulse mark and the design tokens.
 *
 *   node tooling/icons.mjs      (pnpm icons)
 *
 * Writes into apps/web/src/app and apps/admin/src/app:
 *   icon.png        512 x 512, tile with a small radius
 *   apple-icon.png  180 x 180, full-bleed and opaque (iOS cuts the corners itself)
 *   favicon.ico     32 x 32, one PNG in an ICO container
 *
 * Nothing about the look is repeated here. The shape (path, viewBox, stroke) is read from
 * PulseMark.tsx, the color of the mark from the rule Logo.module.css gives it, the values from
 * tokens.css. The script fails when one of them is missing.
 *
 * The admin icon carries a frame, so the two tabs differ in shape and not only in color.
 */
import { readFile, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import sharp from 'sharp';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const MARK_FILE = 'packages/ui/src/components/Logo/PulseMark.tsx';
const MARK_STYLE_FILE = 'packages/ui/src/components/Logo/Logo.module.css';
const TOKENS_FILE = 'packages/ui/src/tokens.css';

const BACKGROUND_TOKEN = '--np-bg';

/**
 * Geometry as fractions of the edge length. `padding` is the distance of the mark from the edge,
 * `frame` the admin frame: stroke width, distance from the edge and corner radius.
 */
const SHAPES = [
  {
    file: 'icon.png',
    size: 512,
    radius: 0.125,
    padding: { web: 0.17, admin: 0.215 },
    frame: { width: 0.045, inset: 0, radius: 0.125 },
  },
  {
    file: 'apple-icon.png',
    size: 180,
    radius: 0,
    opaque: true,
    padding: { web: 0.2, admin: 0.25 },
    // Inside the corners iOS cuts off.
    frame: { width: 0.045, inset: 0.075, radius: 0.16 },
  },
  {
    file: 'favicon.ico',
    size: 32,
    radius: 0.125,
    ico: true,
    padding: { web: 0.11, admin: 0.19 },
    // 2 px at 32, 1 px in a 16 px tab.
    frame: { width: 0.0625, inset: 0, radius: 0.125 },
  },
];

const APPS = [
  { name: 'web', dir: 'apps/web/src/app', framed: false },
  { name: 'admin', dir: 'apps/admin/src/app', framed: true },
];

const read = (file) => readFile(path.join(ROOT, file), 'utf8');

/** The capture groups of `pattern` in `source`. Throws when the source no longer has it. */
function capture(source, pattern, what, file) {
  const match = pattern.exec(source);
  if (!match) {
    throw new Error(`${file}: ${what} not found. tooling/icons.mjs reads it from this file.`);
  }
  return match.slice(1);
}

async function readMark() {
  const source = await read(MARK_FILE);
  const [d] = capture(source, /PULSE_MARK_PATH\s*=\s*'([^']+)'/, 'PULSE_MARK_PATH', MARK_FILE);
  const [minX, minY, width, height] = capture(
    source,
    /viewBox="(-?[\d.]+) (-?[\d.]+) ([\d.]+) ([\d.]+)"/,
    'the viewBox',
    MARK_FILE,
  ).map(Number);
  const [strokeWidth] = capture(source, /strokeWidth="([\d.]+)"/, 'strokeWidth', MARK_FILE);
  const [linecap] = capture(source, /strokeLinecap="([a-z]+)"/, 'strokeLinecap', MARK_FILE);
  const [linejoin] = capture(source, /strokeLinejoin="([a-z]+)"/, 'strokeLinejoin', MARK_FILE);
  return { d, minX, minY, width, height, strokeWidth: Number(strokeWidth), linecap, linejoin };
}

/** The token the stylesheet of the logo gives the mark, e.g. "--np-accent". */
async function readMarkToken() {
  const source = await read(MARK_STYLE_FILE);
  const [token] = capture(
    source,
    /\.mark\s*\{[^}]*?\bcolor:\s*var\((--np-[\w-]+)\)/,
    'the color of .mark as var(--np-*)',
    MARK_STYLE_FILE,
  );
  return token;
}

async function readTokens() {
  const source = await read(TOKENS_FILE);
  const [block] = capture(source, /:root\s*\{([\s\S]*?)\n\}/, 'the :root block', TOKENS_FILE);
  const tokens = new Map();
  const declarations = block.replace(/\/\*[\s\S]*?\*\//g, '');
  for (const [, name, value] of declarations.matchAll(/(--np-[\w-]+)\s*:\s*([^;]+);/g)) {
    tokens.set(name, value.trim());
  }
  return tokens;
}

/** The value of a color token, following var() references. Only plain hex colors can be drawn. */
function resolveColor(tokens, name, seen = []) {
  if (seen.includes(name)) throw new Error(`${TOKENS_FILE}: ${name} refers to itself.`);
  const value = tokens.get(name);
  if (value === undefined) throw new Error(`${TOKENS_FILE}: the token ${name} is missing.`);
  const reference = /^var\((--np-[\w-]+)\)$/.exec(value);
  if (reference) return resolveColor(tokens, reference[1], [...seen, name]);
  if (!/^#[0-9a-f]{6}$/i.test(value)) {
    throw new Error(`${TOKENS_FILE}: ${name} is "${value}", the icons need a six digit hex color.`);
  }
  return value;
}

function markElement(mark, color) {
  return (
    `<path d="${mark.d}" fill="none" stroke="${color}" stroke-width="${mark.strokeWidth}" ` +
    `stroke-linecap="${mark.linecap}" stroke-linejoin="${mark.linejoin}"/>`
  );
}

/**
 * The box the drawn mark covers, in viewBox units. The path is not centred in its viewBox, so the
 * mark is rendered once and measured instead of trusting the viewBox.
 */
async function measureMark(mark, color) {
  const scale = 40;
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" width="${mark.width * scale}" height="${mark.height * scale}" ` +
    `viewBox="${mark.minX} ${mark.minY} ${mark.width} ${mark.height}">${markElement(mark, color)}</svg>`;
  const { info } = await sharp(Buffer.from(svg)).trim().toBuffer({ resolveWithObject: true });
  if (info.width >= mark.width * scale || info.height >= mark.height * scale) {
    throw new Error(`${MARK_FILE}: the mark fills its viewBox, it cannot be measured.`);
  }
  return {
    x: mark.minX - (info.trimOffsetLeft ?? 0) / scale,
    y: mark.minY - (info.trimOffsetTop ?? 0) / scale,
    width: info.width / scale,
    height: info.height / scale,
  };
}

function iconSvg({ shape, app, mark, box, colors }) {
  const { size } = shape;
  const parts = [
    `<rect width="${size}" height="${size}" rx="${size * shape.radius}" fill="${colors.background}"/>`,
  ];

  if (app.framed) {
    const stroke = size * shape.frame.width;
    const offset = size * shape.frame.inset + stroke / 2;
    const radius = Math.max(0, size * shape.frame.radius - stroke / 2);
    parts.push(
      `<rect x="${offset}" y="${offset}" width="${size - 2 * offset}" height="${size - 2 * offset}" ` +
        `rx="${radius}" fill="none" stroke="${colors.mark}" stroke-width="${stroke}"/>`,
    );
  }

  const inner = size * (1 - 2 * shape.padding[app.name]);
  const scale = Math.min(inner / box.width, inner / box.height);
  const x = size / 2 - (box.x + box.width / 2) * scale;
  const y = size / 2 - (box.y + box.height / 2) * scale;
  parts.push(`<g transform="translate(${x} ${y}) scale(${scale})">${markElement(mark, colors.mark)}</g>`);

  return (
    `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" ` +
    `viewBox="0 0 ${size} ${size}">${parts.join('')}</svg>`
  );
}

/** One PNG in an ICO container: 6-byte header, one 16-byte directory entry, the PNG bytes. */
function toIco(png, size) {
  if (size > 256) throw new Error(`An ICO image is at most 256 px wide, not ${size}.`);
  const header = Buffer.alloc(6);
  header.writeUInt16LE(0, 0); // reserved
  header.writeUInt16LE(1, 2); // type: icon
  header.writeUInt16LE(1, 4); // number of images

  const entry = Buffer.alloc(16);
  entry.writeUInt8(size % 256, 0); // width, 0 stands for 256
  entry.writeUInt8(size % 256, 1); // height
  entry.writeUInt8(0, 2); // colors in the palette: none
  entry.writeUInt8(0, 3); // reserved
  entry.writeUInt16LE(1, 4); // color planes
  entry.writeUInt16LE(32, 6); // bits per pixel
  entry.writeUInt32LE(png.length, 8); // size of the image data
  entry.writeUInt32LE(header.length + entry.length, 12); // offset of the image data

  return Buffer.concat([header, entry, png]);
}

const mark = await readMark();
const tokens = await readTokens();
const colors = {
  background: resolveColor(tokens, BACKGROUND_TOKEN),
  mark: resolveColor(tokens, await readMarkToken()),
};
const box = await measureMark(mark, colors.mark);

for (const app of APPS) {
  for (const shape of SHAPES) {
    const svg = iconSvg({ shape, app, mark, box, colors });
    let image = sharp(Buffer.from(svg));
    image = shape.opaque ? image.removeAlpha() : image.ensureAlpha();
    const png = await image.png({ compressionLevel: 9, palette: false }).toBuffer();
    const file = `${app.dir}/${shape.file}`;
    await writeFile(path.join(ROOT, file), shape.ico ? toIco(png, shape.size) : png);
    process.stdout.write(`${file}  ${shape.size} x ${shape.size}\n`);
  }
}

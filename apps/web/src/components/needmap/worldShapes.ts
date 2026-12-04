import 'server-only';

import world from '@netpulse/globe/assets/countries-110m.json';
import { decodeWorld, type WorldTopology } from '@netpulse/globe/core';

/** A country outline as an SVG path in the flat map: x = longitude + 180, y = 90 - latitude. */
export interface CountryOutline {
  code: string;
  d: string;
}

/** Shown part of the map: 84° N to 58° S. Antarctica has no coverage needs. */
export const MAP_VIEWBOX = { x: 0, y: 6, width: 360, height: 142 } as const;

function round(value: number): string {
  return (Math.round(value * 10) / 10).toString();
}

function ringPath(ring: Float64Array): string {
  let d = '';
  for (let i = 0; i + 1 < ring.length; i += 2) {
    d += `${i === 0 ? 'M' : 'L'}${round(ring[i]! + 180)} ${round(90 - ring[i + 1]!)}`;
  }
  return `${d}Z`;
}

let cached: CountryOutline[] | null = null;

/**
 * Country outlines of Natural Earth 1:110m (from @netpulse/globe), drawn once on the server.
 * Features without an ISO code and Antarctica are left out.
 */
export function worldOutlines(): CountryOutline[] {
  if (cached) return cached;
  const decoded = decodeWorld(world as unknown as WorldTopology);
  cached = decoded.countries
    .filter((shape) => shape.code !== null && shape.code !== 'AQ')
    .map((shape) => ({
      code: shape.code!,
      d: shape.polygons.map((polygon) => polygon.map(ringPath).join('')).join(''),
    }));
  return cached;
}

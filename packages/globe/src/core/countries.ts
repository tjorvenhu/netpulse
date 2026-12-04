import earcut from "earcut";
import { feature, mesh } from "topojson-client";
import type { GeometryCollection, Topology } from "topojson-specification";
import type { MultiLineString, MultiPolygon, Polygon } from "geojson";
import { DEG, latLonToVec3, wrapLon } from "./geo";

export interface CountryProperties {
  a2: string | null;
  name: string;
}

export type WorldTopology = Topology<{ countries: GeometryCollection<CountryProperties> }>;

export interface CountryShape {
  index: number;
  /** ISO 3166-1 alpha-2, null for the few Natural Earth features without one. */
  code: string | null;
  name: string;
  /** Polygons, each a list of rings (outer first), each ring flat [lon, lat, ...] and closed. */
  polygons: Float64Array[][];
  /** [minLon, minLat, maxLon, maxLat] */
  bbox: [number, number, number, number];
  /** Representative point: centroid of the largest polygon. */
  lat: number;
  lon: number;
}

export interface World {
  countries: CountryShape[];
  byCode: Map<string, number>;
  /** Borders between two countries, as line strings of [lon, lat]. */
  borders: number[][][];
  /** Coastlines: country edges without a neighbour. */
  coast: number[][][];
}

function ringArea(ring: Float64Array): number {
  let area = 0;
  for (let i = 0; i + 3 < ring.length; i += 2) {
    area += ring[i]! * ring[i + 3]! - ring[i + 2]! * ring[i + 1]!;
  }
  return area / 2;
}

function ringCentroid(ring: Float64Array): { lon: number; lat: number } {
  let cx = 0;
  let cy = 0;
  let area = 0;
  for (let i = 0; i + 3 < ring.length; i += 2) {
    const cross = ring[i]! * ring[i + 3]! - ring[i + 2]! * ring[i + 1]!;
    cx += (ring[i]! + ring[i + 2]!) * cross;
    cy += (ring[i + 1]! + ring[i + 3]!) * cross;
    area += cross;
  }
  if (Math.abs(area) < 1e-12) return { lon: ring[0] ?? 0, lat: ring[1] ?? 0 };
  return { lon: cx / (3 * area), lat: cy / (3 * area) };
}

export function decodeWorld(topology: WorldTopology): World {
  const object = topology.objects.countries;
  const collection = feature(topology, object);
  const countries: CountryShape[] = [];
  const byCode = new Map<string, number>();

  collection.features.forEach((item, index) => {
    const geometry = item.geometry as Polygon | MultiPolygon | null;
    const raw = !geometry ? [] : geometry.type === "Polygon" ? [geometry.coordinates] : geometry.coordinates;
    const bbox: [number, number, number, number] = [180, 90, -180, -90];
    let largest = 0;
    let center = { lon: 0, lat: 0 };
    const polygons = raw.map((polygon) =>
      polygon.map((ring, ringIndex) => {
        const flat = new Float64Array(ring.length * 2);
        for (let i = 0; i < ring.length; i++) {
          const lon = ring[i]![0]!;
          const lat = ring[i]![1]!;
          flat[i * 2] = lon;
          flat[i * 2 + 1] = lat;
          if (ringIndex === 0) {
            if (lon < bbox[0]) bbox[0] = lon;
            if (lat < bbox[1]) bbox[1] = lat;
            if (lon > bbox[2]) bbox[2] = lon;
            if (lat > bbox[3]) bbox[3] = lat;
          }
        }
        if (ringIndex === 0) {
          const area = Math.abs(ringArea(flat));
          if (area > largest) {
            largest = area;
            center = ringCentroid(flat);
          }
        }
        return flat;
      }),
    );
    const properties = item.properties;
    const code = properties?.a2 ?? null;
    countries.push({ index, code, name: properties?.name ?? "", polygons, bbox, lat: center.lat, lon: center.lon });
    if (code && !byCode.has(code)) byCode.set(code, index);
  });

  const borders = (mesh(topology, object, (a, b) => a !== b) as MultiLineString).coordinates;
  const coast = (mesh(topology, object, (a, b) => a === b) as MultiLineString).coordinates;
  return { countries, byCode, borders, coast };
}

function pointInRing(lon: number, lat: number, ring: Float64Array): boolean {
  let inside = false;
  for (let i = 0, j = ring.length - 2; i < ring.length; j = i, i += 2) {
    const xi = ring[i]!;
    const yi = ring[i + 1]!;
    const xj = ring[j]!;
    const yj = ring[j + 1]!;
    if (yi > lat !== yj > lat && lon < ((xj - xi) * (lat - yi)) / (yj - yi) + xi) inside = !inside;
  }
  return inside;
}

/**
 * Finds the country under a coordinate: a coarse grid over polygon bounding
 * boxes narrows the candidates, then an even-odd test decides.
 */
export class CountryIndex {
  private static readonly CELL = 3;
  private readonly columns = 360 / CountryIndex.CELL;
  private readonly rows = 180 / CountryIndex.CELL;
  private readonly buckets: (number[] | undefined)[];
  /** Flattened polygon list: country index and the rings. */
  private readonly polygonCountry: number[] = [];
  private readonly polygonRings: Float64Array[][] = [];
  private readonly polygonBox: number[] = [];

  constructor(readonly world: World) {
    this.buckets = new Array<number[] | undefined>(this.columns * this.rows);
    for (const country of world.countries) {
      for (const rings of country.polygons) {
        const outer = rings[0];
        if (!outer) continue;
        let minLon = 180;
        let minLat = 90;
        let maxLon = -180;
        let maxLat = -90;
        for (let i = 0; i < outer.length; i += 2) {
          const lon = outer[i]!;
          const lat = outer[i + 1]!;
          if (lon < minLon) minLon = lon;
          if (lon > maxLon) maxLon = lon;
          if (lat < minLat) minLat = lat;
          if (lat > maxLat) maxLat = lat;
        }
        const id = this.polygonCountry.length;
        this.polygonCountry.push(country.index);
        this.polygonRings.push(rings);
        this.polygonBox.push(minLon, minLat, maxLon, maxLat);
        const c0 = this.column(minLon);
        const c1 = this.column(maxLon);
        const r0 = this.row(minLat);
        const r1 = this.row(maxLat);
        for (let r = r0; r <= r1; r++) {
          for (let c = c0; c <= c1; c++) {
            const key = r * this.columns + c;
            (this.buckets[key] ??= []).push(id);
          }
        }
      }
    }
  }

  private column(lon: number): number {
    return Math.min(this.columns - 1, Math.max(0, Math.floor((lon + 180) / CountryIndex.CELL)));
  }

  private row(lat: number): number {
    return Math.min(this.rows - 1, Math.max(0, Math.floor((lat + 90) / CountryIndex.CELL)));
  }

  /** Index of the country containing the point, or -1 over water. */
  locate(lat: number, lon: number): number {
    const x = wrapLon(lon);
    const bucket = this.buckets[this.row(lat) * this.columns + this.column(x)];
    if (!bucket) return -1;
    for (const id of bucket) {
      const b = id * 4;
      if (x < this.polygonBox[b]! || lat < this.polygonBox[b + 1]! || x > this.polygonBox[b + 2]! || lat > this.polygonBox[b + 3]!) continue;
      const rings = this.polygonRings[id]!;
      if (!pointInRing(x, lat, rings[0]!)) continue;
      let inHole = false;
      for (let h = 1; h < rings.length; h++) {
        if (pointInRing(x, lat, rings[h]!)) {
          inHole = true;
          break;
        }
      }
      if (!inHole) return this.polygonCountry[id]!;
    }
    return -1;
  }
}

/**
 * Turns line strings into segment pairs on the unit sphere: 6 floats per
 * segment (start xyz, end xyz). Long segments are subdivided in lon/lat so
 * that a border along a parallel stays on the parallel instead of cutting
 * the corner as a chord.
 */
export function linesToSegments(lines: readonly (readonly (readonly number[])[])[], maxStepDeg = 1): Float32Array {
  const out: number[] = [];
  const a = [0, 0, 0];
  const b = [0, 0, 0];
  for (const line of lines) {
    for (let i = 0; i + 1 < line.length; i++) {
      const lon0 = line[i]![0]!;
      const lat0 = line[i]![1]!;
      const lon1 = line[i + 1]![0]!;
      const lat1 = line[i + 1]![1]!;
      // Natural Earth cuts polygons at the antimeridian and closes Antarctica
      // along the south pole. Those edges are artefacts of the flat data,
      // not coastlines.
      if ((Math.abs(lon0) > 179.999 && Math.abs(lon1) > 179.999) || (lat0 < -89.99 && lat1 < -89.99)) continue;
      let dLon = lon1 - lon0;
      if (dLon > 180) dLon -= 360;
      else if (dLon < -180) dLon += 360;
      const span = Math.max(Math.abs(lat1 - lat0), Math.abs(dLon) * Math.max(0.15, Math.cos(((lat0 + lat1) / 2) * DEG)));
      const steps = Math.max(1, Math.ceil(span / maxStepDeg));
      latLonToVec3(lat0, lon0, a);
      for (let s = 1; s <= steps; s++) {
        const t = s / steps;
        latLonToVec3(lat0 + (lat1 - lat0) * t, lon0 + dLon * t, b);
        out.push(a[0]!, a[1]!, a[2]!, b[0]!, b[1]!, b[2]!);
        a[0] = b[0]!;
        a[1] = b[1]!;
        a[2] = b[2]!;
      }
    }
  }
  return new Float32Array(out);
}

/** Graticule as line strings of [lon, lat]. */
export function graticuleLines(stepDeg = 15): number[][][] {
  const lines: number[][][] = [];
  for (let lon = -180; lon < 180; lon += stepDeg) {
    lines.push([
      [lon, -80],
      [lon, 80],
    ]);
  }
  for (let lat = -75; lat <= 75; lat += stepDeg) {
    lines.push([
      [-180, lat],
      [180, lat],
    ]);
  }
  return lines;
}

function planarLength(lon0: number, lat0: number, lon1: number, lat1: number): number {
  const scale = Math.max(0.2, Math.cos(((lat0 + lat1) / 2) * DEG));
  return Math.hypot(lat1 - lat0, (lon1 - lon0) * scale);
}

/**
 * Triangulates one country for the fill layer. Triangles come from earcut in
 * the lon/lat plane and are then split at the midpoint of their longest edge
 * until no edge is longer than `maxEdgeDeg`. Splitting depends only on the
 * edge, so two triangles sharing an edge split it at the same point and no
 * cracks appear. Short edges keep the flat triangles close to the sphere and
 * the country edge on the border line.
 *
 * Appends [lon, lat] pairs of triangle corners to `out`.
 */
export function triangulateCountry(shape: CountryShape, maxEdgeDeg: number, out: number[]): void {
  const stack: number[] = [];
  for (const rings of shape.polygons) {
    const flat: number[] = [];
    const holes: number[] = [];
    for (let r = 0; r < rings.length; r++) {
      const ring = rings[r]!;
      if (r > 0) holes.push(flat.length / 2);
      // The ring is closed; earcut wants it open.
      for (let i = 0; i < ring.length - 2; i++) flat.push(ring[i]!);
    }
    const triangles = earcut(flat, holes, 2);
    for (let t = 0; t < triangles.length; t += 3) {
      const ia = triangles[t]! * 2;
      const ib = triangles[t + 1]! * 2;
      const ic = triangles[t + 2]! * 2;
      stack.push(flat[ia]!, flat[ia + 1]!, flat[ib]!, flat[ib + 1]!, flat[ic]!, flat[ic + 1]!);
      while (stack.length > 0) {
        const cy = stack.pop()!;
        const cx = stack.pop()!;
        const by = stack.pop()!;
        const bx = stack.pop()!;
        const ay = stack.pop()!;
        const ax = stack.pop()!;
        const ab = planarLength(ax, ay, bx, by);
        const bc = planarLength(bx, by, cx, cy);
        const ca = planarLength(cx, cy, ax, ay);
        const longest = Math.max(ab, bc, ca);
        if (longest <= maxEdgeDeg) {
          out.push(ax, ay, bx, by, cx, cy);
        } else if (longest === ab) {
          const mx = (ax + bx) / 2;
          const my = (ay + by) / 2;
          stack.push(ax, ay, mx, my, cx, cy, mx, my, bx, by, cx, cy);
        } else if (longest === bc) {
          const mx = (bx + cx) / 2;
          const my = (by + cy) / 2;
          stack.push(ax, ay, bx, by, mx, my, ax, ay, mx, my, cx, cy);
        } else {
          const mx = (cx + ax) / 2;
          const my = (cy + ay) / 2;
          stack.push(ax, ay, bx, by, mx, my, mx, my, bx, by, cx, cy);
        }
      }
    }
  }
}

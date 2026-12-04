import type { EntityRef } from "../types";
import type { CountryIndex } from "./countries";
import { angularDistance, EARTH_RADIUS_KM, latLonToVec3, type LatLon } from "./geo";
import { arcHeight, type Scene, type SceneArc } from "./scene";

/**
 * What picking needs from a renderer. The 3D globe and the 2D map both
 * implement it, so there is one picking routine for both.
 */
export interface Projector {
  /**
   * Projects a point given as a unit vector, lifted by `height` earth radii,
   * to CSS pixels relative to the canvas. Returns false when the point is
   * hidden (far side of the globe, outside the map).
   */
  project(x: number, y: number, z: number, height: number, out: number[]): boolean;
  /** Ground position under a pixel, false when the pixel misses the earth. */
  unproject(sx: number, sy: number, out: LatLon): boolean;
  /** Factor applied to mark radii at the current zoom. */
  markScale(): number;
  /**
   * Longest plausible distance in pixels between two neighbouring samples of
   * a line. On a flat map a line that crosses the edge jumps to the other
   * side; such a jump is not part of the line.
   */
  readonly segmentLimit?: number;
}

export interface PickOptions {
  /** Extra hit distance around marks and arcs in CSS pixels. Larger for touch. */
  tolerance: number;
  /** Number of arcs that are currently drawn (the scene lists more). */
  arcLimit: number;
  countries: CountryIndex | null;
}

const screen = [0, 0];
const ground: LatLon = { lat: 0, lon: 0 };
const from = [0, 0, 0];
const to = [0, 0, 0];

/** Position on an arc at fraction t as a unit vector plus height. Writes x, y, z, height into out. */
export function arcPoint(arc: SceneArc, t: number, a: number[], b: number[], out: number[]): void {
  const omega = arc.angle;
  const sinOmega = Math.sin(omega) || 1e-9;
  const ka = Math.sin((1 - t) * omega) / sinOmega;
  const kb = Math.sin(t * omega) / sinOmega;
  const x = ka * a[0]! + kb * b[0]!;
  const y = ka * a[1]! + kb * b[1]!;
  const z = ka * a[2]! + kb * b[2]!;
  const length = Math.hypot(x, y, z) || 1;
  out[0] = x / length;
  out[1] = y / length;
  out[2] = z / length;
  out[3] = arcHeight(omega) * Math.sin(Math.PI * t);
}

function distanceToSegmentSq(px: number, py: number, ax: number, ay: number, bx: number, by: number): number {
  const dx = bx - ax;
  const dy = by - ay;
  const lengthSq = dx * dx + dy * dy;
  let t = lengthSq > 0 ? ((px - ax) * dx + (py - ay) * dy) / lengthSq : 0;
  t = t < 0 ? 0 : t > 1 ? 1 : t;
  const cx = ax + dx * t;
  const cy = ay + dy * t;
  return (px - cx) ** 2 + (py - cy) ** 2;
}

const ARC_SAMPLES = 20;
const point = [0, 0, 0, 0];

/**
 * The entity under a pixel. Order of precedence: marks (the nearest one),
 * then arcs and cables, then incident areas (the smallest one containing the
 * point), then the country.
 */
export function pickScene(scene: Scene, projector: Projector, sx: number, sy: number, options: PickOptions): EntityRef | null {
  const scale = projector.markScale();
  let best: EntityRef | null = null;
  let bestScore = Infinity;

  for (const mark of scene.marks) {
    if (!projector.project(mark.x, mark.y, mark.z, 0, screen)) continue;
    const reach = mark.radius * scale + options.tolerance;
    const dx = screen[0]! - sx;
    const dy = screen[1]! - sy;
    if (dx > reach || dx < -reach || dy > reach || dy < -reach) continue;
    const distance = Math.hypot(dx, dy);
    if (distance > reach) continue;
    // Normalized by reach, so that a small mark on top of a large one can be hit.
    const score = distance / reach;
    if (score < bestScore) {
      bestScore = score;
      best = mark.ref;
    }
  }
  if (best) return best;

  const lineReach = (2.5 + options.tolerance) ** 2;
  const jump = projector.segmentLimit ?? Infinity;
  const arcCount = Math.min(scene.arcs.length, options.arcLimit);
  for (let i = 0; i < arcCount; i++) {
    const arc = scene.arcs[i]!;
    latLonToVec3(arc.fromLat, arc.fromLon, from);
    latLonToVec3(arc.toLat, arc.toLon, to);
    let previousVisible = false;
    let px = 0;
    let py = 0;
    for (let s = 0; s <= ARC_SAMPLES; s++) {
      arcPoint(arc, s / ARC_SAMPLES, from, to, point);
      const visible = projector.project(point[0]!, point[1]!, point[2]!, point[3]!, screen);
      if (visible && previousVisible && Math.abs(screen[0]! - px) < jump) {
        const d = distanceToSegmentSq(sx, sy, px, py, screen[0]!, screen[1]!);
        if (d < lineReach && d < bestScore) {
          bestScore = d;
          best = arc.ref;
        }
      }
      previousVisible = visible;
      px = screen[0]!;
      py = screen[1]!;
    }
  }
  for (const cable of scene.cables) {
    let previousVisible = false;
    let px = 0;
    let py = 0;
    for (const [lon, lat] of cable.path) {
      latLonToVec3(lat, lon, from);
      const visible = projector.project(from[0]!, from[1]!, from[2]!, 0, screen);
      if (visible && previousVisible && Math.abs(screen[0]! - px) < jump) {
        const d = distanceToSegmentSq(sx, sy, px, py, screen[0]!, screen[1]!);
        if (d < lineReach && d < bestScore) {
          bestScore = d;
          best = cable.ref;
        }
      }
      previousVisible = visible;
      px = screen[0]!;
      py = screen[1]!;
    }
  }
  if (best) return best;

  if (!projector.unproject(sx, sy, ground)) return null;

  let smallest = Infinity;
  for (const ring of scene.rings) {
    const distanceKm = angularDistance(ground.lat, ground.lon, ring.lat, ring.lon) * EARTH_RADIUS_KM;
    if (distanceKm <= ring.radiusKm && ring.radiusKm < smallest) {
      smallest = ring.radiusKm;
      best = ring.ref;
    }
  }
  if (best) return best;

  if (options.countries) {
    const index = options.countries.locate(ground.lat, ground.lon);
    const country = index >= 0 ? options.countries.world.countries[index] : undefined;
    if (country) return { type: "country", id: country.code ?? `ne:${country.name}` };
  }
  return null;
}

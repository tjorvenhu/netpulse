/**
 * Geographic math on the unit sphere.
 *
 * Convention used by every renderer and shader in this package:
 *   x = cos(lat) cos(lon), y = sin(lat), z = -cos(lat) sin(lon)
 * North is +y. Longitude 0 is +x. East is -z, so that a camera looking at the
 * globe with north up sees east on the right.
 */

export const DEG = Math.PI / 180;
export const RAD = 180 / Math.PI;
export const EARTH_RADIUS_KM = 6371.0088;

export interface LatLon {
  lat: number;
  lon: number;
}

export type Vec3Like = Float32Array | Float64Array | number[];

export function clamp(value: number, min: number, max: number): number {
  return value < min ? min : value > max ? max : value;
}

export function lerp(a: number, b: number, t: number): number {
  return a + (b - a) * t;
}

export function smoothstep(edge0: number, edge1: number, x: number): number {
  const t = clamp((x - edge0) / (edge1 - edge0), 0, 1);
  return t * t * (3 - 2 * t);
}

/** Wraps a longitude into [-180, 180). */
export function wrapLon(lon: number): number {
  const wrapped = ((((lon + 180) % 360) + 360) % 360) - 180;
  return wrapped;
}

/** Shortest signed difference b - a in degrees, in [-180, 180). */
export function lonDelta(a: number, b: number): number {
  return wrapLon(b - a);
}

export function latLonToVec3(lat: number, lon: number, out: Vec3Like, offset = 0, radius = 1): Vec3Like {
  const phi = lat * DEG;
  const lambda = lon * DEG;
  const c = Math.cos(phi) * radius;
  out[offset] = c * Math.cos(lambda);
  out[offset + 1] = Math.sin(phi) * radius;
  out[offset + 2] = -c * Math.sin(lambda);
  return out;
}

export function vec3ToLatLon(x: number, y: number, z: number, out: LatLon = { lat: 0, lon: 0 }): LatLon {
  const length = Math.hypot(x, y, z) || 1;
  out.lat = Math.asin(clamp(y / length, -1, 1)) * RAD;
  out.lon = Math.atan2(-z, x) * RAD;
  return out;
}

/** Central angle between two points in radians (haversine, stable for small distances). */
export function angularDistance(lat1: number, lon1: number, lat2: number, lon2: number): number {
  const p1 = lat1 * DEG;
  const p2 = lat2 * DEG;
  const dp = (lat2 - lat1) * DEG;
  const dl = (lon2 - lon1) * DEG;
  const a = Math.sin(dp / 2) ** 2 + Math.cos(p1) * Math.cos(p2) * Math.sin(dl / 2) ** 2;
  return 2 * Math.asin(Math.min(1, Math.sqrt(a)));
}

export function haversineKm(lat1: number, lon1: number, lat2: number, lon2: number): number {
  return angularDistance(lat1, lon1, lat2, lon2) * EARTH_RADIUS_KM;
}

/**
 * Point at fraction t on the great circle from a to b. For antipodal points
 * the route is not unique; the meridian through a is used.
 */
export function greatCircleInterpolate(a: LatLon, b: LatLon, t: number, out: LatLon = { lat: 0, lon: 0 }): LatLon {
  const omega = angularDistance(a.lat, a.lon, b.lat, b.lon);
  if (omega < 1e-9) {
    out.lat = a.lat;
    out.lon = a.lon;
    return out;
  }
  const sinOmega = Math.sin(omega);
  if (sinOmega < 1e-9) {
    out.lat = clamp(a.lat + (b.lat - a.lat) * t, -90, 90);
    out.lon = t < 0.5 ? a.lon : b.lon;
    return out;
  }
  const ka = Math.sin((1 - t) * omega) / sinOmega;
  const kb = Math.sin(t * omega) / sinOmega;
  const ca = Math.cos(a.lat * DEG);
  const cb = Math.cos(b.lat * DEG);
  const x = ka * ca * Math.cos(a.lon * DEG) + kb * cb * Math.cos(b.lon * DEG);
  const y = ka * Math.sin(a.lat * DEG) + kb * Math.sin(b.lat * DEG);
  const z = -(ka * ca * Math.sin(a.lon * DEG) + kb * cb * Math.sin(b.lon * DEG));
  return vec3ToLatLon(x, y, z, out);
}

/** Point reached from (lat, lon) after travelling `angle` radians on the initial bearing (degrees, clockwise from north). */
export function destinationPoint(lat: number, lon: number, bearing: number, angle: number, out: LatLon = { lat: 0, lon: 0 }): LatLon {
  const phi = lat * DEG;
  const theta = bearing * DEG;
  const sinPhi2 = Math.sin(phi) * Math.cos(angle) + Math.cos(phi) * Math.sin(angle) * Math.cos(theta);
  const phi2 = Math.asin(clamp(sinPhi2, -1, 1));
  const y = Math.sin(theta) * Math.sin(angle) * Math.cos(phi);
  const x = Math.cos(angle) - Math.sin(phi) * sinPhi2;
  out.lat = phi2 * RAD;
  out.lon = wrapLon(lon + Math.atan2(y, x) * RAD);
  return out;
}

/**
 * Whether a point on the unit sphere is on the side facing a camera at
 * (cx, cy, cz). The horizon is where the dot product equals 1.
 */
export function isFacingCamera(px: number, py: number, pz: number, cx: number, cy: number, cz: number, margin = 0): boolean {
  return px * cx + py * cy + pz * cz > 1 + margin;
}

/** Formats a coordinate pair like a figure legend: 52.52° N 013.40° E. */
export function formatLatLon(lat: number, lon: number, hemispheres: { n: string; s: string; e: string; w: string }): string {
  const la = Math.abs(lat).toFixed(2).padStart(5, "0");
  const lo = Math.abs(wrapLon(lon)).toFixed(2).padStart(6, "0");
  return `${la}° ${lat >= 0 ? hemispheres.n : hemispheres.s}  ${lo}° ${wrapLon(lon) >= 0 ? hemispheres.e : hemispheres.w}`;
}

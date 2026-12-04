import type { ClusterInfo, ObservedState, ProbeCell } from "../types";
import { DEG, latLonToVec3, vec3ToLatLon } from "./geo";

/** Order used to break ties when picking the dominant state: the more serious state wins. */
export const STATE_RANK: Record<ObservedState, number> = {
  outage: 4,
  degraded: 3,
  operational: 2,
  insufficient_data: 1,
  unknown: 0,
};

const STATES: readonly ObservedState[] = ["operational", "degraded", "outage", "unknown", "insufficient_data"];

/**
 * State of a probe cell. The API contract has no state per cell, so the only
 * statement made without one is whether any node reports.
 */
export function cellState(cell: ProbeCell): ObservedState {
  if (cell.state) return cell.state;
  return cell.online > 0 ? "operational" : "unknown";
}

export interface CellCluster extends ClusterInfo {
  /** Indices into the input array, ascending. */
  members: number[];
}

/**
 * Altitude (earth radii above the surface) to cluster grid size in degrees.
 * 0 means no clustering.
 */
export const CLUSTER_LEVELS: readonly { minAltitude: number; gridDeg: number }[] = [
  { minAltitude: 2.0, gridDeg: 6 },
  { minAltitude: 1.1, gridDeg: 3.5 },
  { minAltitude: 0.55, gridDeg: 2 },
  { minAltitude: 0, gridDeg: 0 },
];

/**
 * Grid size for an altitude. `current` adds hysteresis: the level only
 * changes once the altitude is 8 percent past a threshold, so that a camera
 * resting on a threshold does not flicker between two levels.
 */
export function clusterGridForAltitude(altitude: number, current?: number): number {
  const pick = (alt: number): number => {
    for (const level of CLUSTER_LEVELS) if (alt >= level.minAltitude) return level.gridDeg;
    return 0;
  };
  const direct = pick(altitude);
  if (current === undefined || direct === current) return direct;
  return pick(altitude * 1.08) === current || pick(altitude / 1.08) === current ? current : direct;
}

/**
 * Merges probe cells into clusters on a grid whose columns widen toward the
 * poles, so that clusters cover similar areas. Deterministic: the same cells
 * in any order give the same clusters in the same order. Node counts are
 * preserved exactly.
 */
export function clusterCells(cells: readonly ProbeCell[], gridDeg: number): CellCluster[] {
  if (gridDeg <= 0) return [];
  const rows = Math.max(1, Math.round(180 / gridDeg));
  const buckets = new Map<number, CellCluster & { sx: number; sy: number; sz: number }>();
  const scratch = [0, 0, 0];

  for (let index = 0; index < cells.length; index++) {
    const cell = cells[index]!;
    const row = Math.min(rows - 1, Math.max(0, Math.floor(((cell.lat + 90) / 180) * rows)));
    const rowCenterLat = ((row + 0.5) / rows) * 180 - 90;
    const columns = Math.max(1, Math.round((360 * Math.cos(rowCenterLat * DEG)) / gridDeg));
    const lon = ((((cell.lon + 180) % 360) + 360) % 360) / 360;
    const column = Math.min(columns - 1, Math.floor(lon * columns));
    const key = row * 4096 + column;

    let bucket = buckets.get(key);
    if (!bucket) {
      bucket = {
        id: `g${gridDeg}:${row}:${column}`,
        lat: 0,
        lon: 0,
        cells: 0,
        nodes: 0,
        online: 0,
        state: "unknown",
        byState: { operational: 0, degraded: 0, outage: 0, unknown: 0, insufficient_data: 0 },
        members: [],
        sx: 0,
        sy: 0,
        sz: 0,
      };
      buckets.set(key, bucket);
    }
    const weight = Math.max(1, cell.nodes);
    latLonToVec3(cell.lat, cell.lon, scratch);
    bucket.sx += scratch[0]! * weight;
    bucket.sy += scratch[1]! * weight;
    bucket.sz += scratch[2]! * weight;
    bucket.cells += 1;
    bucket.nodes += cell.nodes;
    bucket.online += cell.online;
    bucket.byState[cellState(cell)] += Math.max(1, cell.nodes);
    bucket.members.push(index);
  }

  const keys = [...buckets.keys()].sort((a, b) => a - b);
  const result: CellCluster[] = [];
  const position = { lat: 0, lon: 0 };
  for (const key of keys) {
    const bucket = buckets.get(key)!;
    vec3ToLatLon(bucket.sx, bucket.sy, bucket.sz, position);
    let state: ObservedState = "unknown";
    let best = -1;
    for (const candidate of STATES) {
      const count = bucket.byState[candidate];
      if (count > best || (count === best && count > 0 && STATE_RANK[candidate] > STATE_RANK[state])) {
        best = count;
        state = candidate;
      }
    }
    bucket.members.sort((a, b) => a - b);
    result.push({
      id: bucket.id,
      lat: position.lat,
      lon: position.lon,
      cells: bucket.cells,
      nodes: bucket.nodes,
      online: bucket.online,
      state,
      byState: bucket.byState,
      members: bucket.members,
    });
  }
  return result;
}

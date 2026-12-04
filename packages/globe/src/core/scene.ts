import type {
  EntityRef,
  GlobeBgpEvent,
  GlobeCable,
  GlobeData,
  GlobeEntity,
  GlobeIncident,
  GlobeLayers,
  GlobeLink,
  GlobePoint,
  ObservedState,
  ProbeCell,
  Severity,
} from "../types";
import { cellState, clusterCells, STATE_RANK, type CellCluster } from "./cluster";
import { angularDistance, greatCircleInterpolate, latLonToVec3 } from "./geo";
import { DEFAULT_INCIDENT_RADIUS_KM, nodeRadiusPx } from "./scales";
import { stateColor, type GlobeTheme, type Rgba } from "./theme";

export const SHAPE = { disc: 0, square: 1, diamond: 2, triangle: 3, cross: 4 } as const;
export type MarkShape = (typeof SHAPE)[keyof typeof SHAPE];

export type MarkLayer = "nodes" | "anchors" | "facilities" | "targets" | "incidents" | "bgp";

export interface SceneMark {
  /** Unique within the scene; the instance buffers are diffed by it. */
  key: string;
  ref: EntityRef;
  layer: MarkLayer;
  lat: number;
  lon: number;
  x: number;
  y: number;
  z: number;
  /** Radius in CSS pixels at the reference zoom. */
  radius: number;
  shape: MarkShape;
  /** Outline only. Used for observed entities and for states without data. */
  hollow: boolean;
  tone: "node" | "entity" | "severity" | "info";
  state: ObservedState;
  severity: Severity | null;
  /** 0..1, used for routing events that fade with age. */
  opacity: number;
}

export interface SceneRing {
  key: string;
  ref: EntityRef;
  lat: number;
  lon: number;
  x: number;
  y: number;
  z: number;
  radiusKm: number;
  severity: Severity;
  /** Only confirmed incidents pulse. */
  confirmed: boolean;
}

export interface SceneArc {
  key: string;
  ref: EntityRef;
  fromLat: number;
  fromLon: number;
  toLat: number;
  toLon: number;
  /** Central angle in radians. */
  angle: number;
  estimate: boolean;
  state: ObservedState;
}

export interface SceneCable {
  key: string;
  ref: EntityRef;
  path: [number, number][];
}

export interface SceneCounts {
  cells: number;
  nodes: number;
  nodesOnline: number;
  anchors: number;
  facilities: number;
  targets: number;
  incidents: number;
  links: number;
  linksDrawn: number;
  bgp: number;
  cables: number;
  countries: number;
}

export interface Scene {
  marks: SceneMark[];
  rings: SceneRing[];
  /** Ordered by `rankLinks`: the first N are drawn when the number is capped. */
  arcs: SceneArc[];
  cables: SceneCable[];
  /** Countries affected by a visible incident, with the highest severity. */
  incidentCountries: Map<string, Severity>;
  entities: Map<string, GlobeEntity>;
  /** For cells that are merged into a cluster: cell id to the key of the cluster mark. */
  cellOwner: Map<string, string>;
  counts: SceneCounts;
  /** True when data was passed but contains nothing. */
  empty: boolean;
}

export const SEVERITY_RANK: Record<Severity, number> = { informational: 0, minor: 1, moderate: 2, major: 3, critical: 4 };

/** Routing events older than this are not drawn. */
export const BGP_VISIBLE_MS = 15 * 60_000;

export function entityKey(ref: EntityRef): string {
  return `${ref.type}:${ref.id}`;
}

export function linkId(link: GlobeLink, index: number): string {
  return link.id ?? `link-${index}`;
}

function positionKey(lat: number, lon: number): string {
  return `${lat},${lon}`;
}

export function bgpId(event: GlobeBgpEvent): string {
  return `${event.at}|${event.prefix}|${event.origin_asn}`;
}

function pointLayer(point: GlobePoint): MarkLayer {
  if (point.kind === "anchor") return "anchors";
  if (point.kind === "datacenter" || point.kind === "ixp") return "facilities";
  return "targets";
}

function pointShape(point: GlobePoint): MarkShape {
  switch (point.kind) {
    case "anchor":
    case "datacenter":
      return SHAPE.square;
    case "ixp":
      return SHAPE.diamond;
    default:
      return SHAPE.triangle;
  }
}

function pointRadius(point: GlobePoint): number {
  switch (point.kind) {
    case "anchor":
      return 4.6;
    case "ixp":
      return 4.6;
    case "datacenter":
      return 3.4;
    default:
      return 4.2;
  }
}

const hasData = (state: ObservedState): boolean => state !== "unknown" && state !== "insufficient_data";

const clusterCache = new WeakMap<readonly ProbeCell[], Map<number, CellCluster[]>>();

function clustersFor(cells: readonly ProbeCell[], gridDeg: number): CellCluster[] {
  let levels = clusterCache.get(cells);
  if (!levels) {
    levels = new Map();
    clusterCache.set(cells, levels);
  }
  let clusters = levels.get(gridDeg);
  if (!clusters) {
    clusters = clusterCells(cells, gridDeg);
    levels.set(gridDeg, clusters);
  }
  return clusters;
}

export interface SceneOptions {
  /** Cluster grid in degrees, 0 for individual cells. */
  clusterDeg: number;
  /** Reference time for the age of routing events. */
  timeMs: number;
  cables?: readonly GlobeCable[] | undefined;
}

interface RankedLink {
  link: GlobeLink;
  index: number;
}

/**
 * Orders links for drawing under a cap. Within a state the best evidence
 * comes first (measured before estimated, then by samples). The states are
 * then interleaved so that every prefix of the result shows them in about
 * the proportions of the whole, with each state present from the start.
 * Drawing "problems first" instead would make a healthy network look broken
 * as soon as the cap applies.
 */
export function rankLinks(links: readonly GlobeLink[]): RankedLink[] {
  const groups = new Map<ObservedState, RankedLink[]>();
  links.forEach((link, index) => {
    let group = groups.get(link.state);
    if (!group) groups.set(link.state, (group = []));
    group.push({ link, index });
  });
  const evidence = (link: GlobeLink): number => (link.kind === "measurement" ? 1e9 : 0) + Math.min(link.samples, 1e9 - 1);
  const queues = [...groups.entries()]
    .sort((a, b) => STATE_RANK[b[0]] - STATE_RANK[a[0]])
    .map(([, group]) => ({ items: group.sort((a, b) => evidence(b.link) - evidence(a.link) || a.index - b.index), taken: 0 }));
  const result: RankedLink[] = [];
  while (result.length < links.length) {
    let next = queues[0]!;
    let lowest = Infinity;
    // The queue that is furthest behind its share goes next; the more serious state wins a tie.
    for (const queue of queues) {
      if (queue.taken >= queue.items.length) continue;
      const share = queue.taken / queue.items.length;
      if (share < lowest) {
        lowest = share;
        next = queue;
      }
    }
    result.push(next.items[next.taken++]!);
  }
  return result;
}

/**
 * Turns the data and the layer switches into what a renderer draws. Pure and
 * shared by the 3D globe, the 2D map, picking and the text summary, so that
 * all of them always agree. Nothing is drawn that is not in the data.
 */
export function buildScene(data: Partial<GlobeData> | undefined, layers: GlobeLayers, options: SceneOptions): Scene {
  const marks: SceneMark[] = [];
  const rings: SceneRing[] = [];
  const arcs: SceneArc[] = [];
  const cables: SceneCable[] = [];
  const entities = new Map<string, GlobeEntity>();
  const incidentCountries = new Map<string, Severity>();
  const cellOwner = new Map<string, string>();
  // Where a cell is drawn when it is merged into a cluster, by its position.
  // Link ends that sit on such a cell follow it, so arcs keep meeting a mark.
  const movedCells = new Map<string, { lat: number; lon: number }>();
  const v = [0, 0, 0];

  const cells = data?.cells ?? [];
  const points = [...(data?.anchors ?? []), ...(data?.facilities ?? [])];
  const incidents = data?.incidents ?? [];
  const links = data?.links ?? [];
  const bgp = data?.bgp ?? [];

  const counts: SceneCounts = {
    cells: cells.length,
    nodes: 0,
    nodesOnline: 0,
    anchors: 0,
    facilities: 0,
    targets: 0,
    incidents: incidents.length,
    links: links.length,
    linksDrawn: 0,
    bgp: bgp.length,
    cables: options.cables?.length ?? 0,
    countries: data?.countries?.length ?? 0,
  };
  for (const cell of cells) {
    counts.nodes += cell.nodes;
    counts.nodesOnline += cell.online;
  }

  const pushMark = (mark: Omit<SceneMark, "x" | "y" | "z">): void => {
    latLonToVec3(mark.lat, mark.lon, v);
    marks.push({ ...mark, x: v[0]!, y: v[1]!, z: v[2]! });
  };

  if (layers.nodes) {
    const addCell = (cell: ProbeCell): void => {
      const state = cellState(cell);
      const ref: EntityRef = { type: "cell", id: cell.id };
      entities.set(entityKey(ref), { type: "cell", id: cell.id, lat: cell.lat, lon: cell.lon, cell });
      pushMark({
        key: `cell:${cell.id}`,
        ref,
        layer: "nodes",
        lat: cell.lat,
        lon: cell.lon,
        radius: nodeRadiusPx(cell.nodes),
        shape: SHAPE.disc,
        hollow: !hasData(state),
        tone: "node",
        state,
        severity: null,
        opacity: 1,
      });
    };
    if (options.clusterDeg > 0) {
      for (const cluster of clustersFor(cells, options.clusterDeg)) {
        if (cluster.members.length === 1) {
          addCell(cells[cluster.members[0]!]!);
          continue;
        }
        const ref: EntityRef = { type: "cluster", id: cluster.id };
        const { members, ...info } = cluster;
        for (const member of members) {
          const cell = cells[member]!;
          cellOwner.set(cell.id, `cluster:${cluster.id}`);
          movedCells.set(positionKey(cell.lat, cell.lon), { lat: cluster.lat, lon: cluster.lon });
        }
        entities.set(entityKey(ref), { type: "cluster", id: cluster.id, lat: cluster.lat, lon: cluster.lon, cluster: info });
        pushMark({
          key: `cluster:${cluster.id}`,
          ref,
          layer: "nodes",
          lat: cluster.lat,
          lon: cluster.lon,
          radius: nodeRadiusPx(cluster.nodes),
          shape: SHAPE.disc,
          hollow: !hasData(cluster.state),
          tone: "node",
          state: cluster.state,
          severity: null,
          opacity: 1,
        });
      }
    } else {
      for (const cell of cells) addCell(cell);
    }
  }

  for (const point of points) {
    const layer = pointLayer(point);
    if (layer === "anchors") counts.anchors++;
    else if (layer === "facilities") counts.facilities++;
    else counts.targets++;
    if (!layers[layer as "anchors" | "facilities" | "targets"]) continue;
    const ref: EntityRef = { type: "point", id: point.id };
    entities.set(entityKey(ref), { type: "point", id: point.id, lat: point.lat, lon: point.lon, point });
    pushMark({
      key: `point:${point.id}`,
      ref,
      layer,
      lat: point.lat,
      lon: point.lon,
      radius: pointRadius(point),
      shape: pointShape(point),
      // Our own measuring infrastructure is drawn filled, observed entities as outlines.
      hollow: point.kind !== "anchor" || !hasData(point.state),
      tone: "entity",
      state: point.state,
      severity: null,
      opacity: 1,
    });
  }

  if (layers.incidents) {
    for (const incident of incidents) {
      const ref: EntityRef = { type: "incident", id: incident.id };
      entities.set(entityKey(ref), { type: "incident", id: incident.id, lat: incident.lat, lon: incident.lon, incident });
      for (const code of incident.countries) {
        const known = incidentCountries.get(code);
        if (!known || SEVERITY_RANK[incident.severity] > SEVERITY_RANK[known]) incidentCountries.set(code, incident.severity);
      }
      if (incident.lat === null || incident.lon === null) continue;
      latLonToVec3(incident.lat, incident.lon, v);
      rings.push({
        key: `incident:${incident.id}`,
        ref,
        lat: incident.lat,
        lon: incident.lon,
        x: v[0]!,
        y: v[1]!,
        z: v[2]!,
        radiusKm: incident.radius_km ?? DEFAULT_INCIDENT_RADIUS_KM[incident.severity],
        severity: incident.severity,
        confirmed: incident.status === "confirmed",
      });
      pushMark({
        key: `incident:${incident.id}`,
        ref,
        layer: "incidents",
        lat: incident.lat,
        lon: incident.lon,
        radius: 4.4,
        shape: SHAPE.triangle,
        hollow: false,
        tone: "severity",
        state: "unknown",
        severity: incident.severity,
        opacity: 1,
      });
    }
    // Larger rings first so that a small ring inside a large one stays on top.
    rings.sort((a, b) => b.radiusKm - a.radiusKm || (a.key < b.key ? -1 : 1));
  }

  if (layers.links) {
    const mid = { lat: 0, lon: 0 };
    for (const { link, index } of rankLinks(links)) {
      const from = movedCells.get(positionKey(link.from.lat, link.from.lon)) ?? link.from;
      const to = movedCells.get(positionKey(link.to.lat, link.to.lon)) ?? link.to;
      const angle = angularDistance(from.lat, from.lon, to.lat, to.lon);
      // Both ends at the same place leave nothing to draw.
      if (angle < 0.002) continue;
      const id = linkId(link, index);
      const ref: EntityRef = { type: "link", id };
      greatCircleInterpolate(from, to, 0.5, mid);
      entities.set(entityKey(ref), { type: "link", id, lat: mid.lat, lon: mid.lon, link });
      arcs.push({
        key: `link:${id}`,
        ref,
        fromLat: from.lat,
        fromLon: from.lon,
        toLat: to.lat,
        toLon: to.lon,
        angle,
        estimate: link.kind === "as_path_estimate",
        state: link.state,
      });
    }
    counts.linksDrawn = arcs.length;
  }

  if (layers.bgp) {
    for (const event of bgp) {
      if (event.lat === null || event.lon === null) continue;
      const at = Date.parse(event.at);
      const age = options.timeMs - at;
      if (!Number.isFinite(at) || age < -60_000 || age > BGP_VISIBLE_MS) continue;
      const id = bgpId(event);
      const ref: EntityRef = { type: "bgp", id };
      entities.set(entityKey(ref), { type: "bgp", id, lat: event.lat, lon: event.lon, event });
      pushMark({
        key: `bgp:${id}`,
        ref,
        layer: "bgp",
        lat: event.lat,
        lon: event.lon,
        radius: 4,
        shape: SHAPE.cross,
        hollow: false,
        tone: "info",
        state: "unknown",
        severity: null,
        opacity: Math.max(0.35, 1 - Math.max(0, age) / BGP_VISIBLE_MS),
      });
    }
  }

  if (layers.cables && options.cables) {
    for (const cable of options.cables) {
      if (cable.path.length < 2) continue;
      const ref: EntityRef = { type: "cable", id: cable.id };
      const middle = cable.path[Math.floor(cable.path.length / 2)]!;
      entities.set(entityKey(ref), { type: "cable", id: cable.id, lat: middle[1], lon: middle[0], cable });
      cables.push({ key: `cable:${cable.id}`, ref, path: cable.path });
    }
  }

  const empty =
    data !== undefined &&
    cells.length === 0 &&
    points.length === 0 &&
    incidents.length === 0 &&
    links.length === 0 &&
    bgp.length === 0 &&
    (data.countries?.length ?? 0) === 0;

  return { marks, rings, arcs, cables, incidentCountries, entities, cellOwner, counts, empty };
}

export function markColor(theme: GlobeTheme, mark: SceneMark): Rgba {
  if (mark.tone === "severity" && mark.severity) return theme.severity[mark.severity];
  if (mark.tone === "info") return theme.info;
  return stateColor(theme, mark.state, mark.tone === "node" ? "node" : "entity");
}

/** Incidents that are still open, most severe first. Used by the text summary. */
export function openIncidents(incidents: readonly GlobeIncident[]): GlobeIncident[] {
  return incidents
    .filter((incident) => incident.status !== "resolved" && incident.status !== "false_positive")
    .sort((a, b) => SEVERITY_RANK[b.severity] - SEVERITY_RANK[a.severity] || (a.public_id < b.public_id ? -1 : 1));
}

/** Height of an arc above the surface in earth radii: proportional to the distance it spans. */
export function arcHeight(angle: number): number {
  return 0.004 + 0.14 * (angle / Math.PI);
}

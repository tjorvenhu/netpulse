/**
 * Data shapes rendered by the globe. They are structural copies of the public
 * API contract (packages/api-client/src/types.ts) so that this package has no
 * dependency on the API client. A `GlobeData` from the client can be passed
 * as is. Fields marked "optional extension" do not exist in the contract yet;
 * the globe uses them when present and never makes them up.
 */

export type ObservedState = "operational" | "degraded" | "outage" | "unknown" | "insufficient_data";
export type Severity = "informational" | "minor" | "moderate" | "major" | "critical";
export type IncidentStatus = "suspected" | "investigating" | "confirmed" | "monitoring" | "resolved" | "false_positive";
export type NetworkType = "DC" | "RES" | "MOB" | "ENT" | "EDU" | "UNK";

export interface ProbeCell {
  id: string;
  lat: number;
  lon: number;
  country: string | null;
  nodes: number;
  online: number;
  ipv6: number;
  network_types: Partial<Record<NetworkType, number>>;
  last_result_age_sec: number | null;
  median_latency_ms: number | null;
  loss_pct: number | null;
  /** Optional extension. Without it a cell with reporting nodes is drawn as operational, one without as unknown. */
  state?: ObservedState | undefined;
}

export type GlobePointKind = "anchor" | "datacenter" | "ixp" | "cloud_region" | "dns_site" | "target";

export interface GlobePoint {
  id: string;
  kind: GlobePointKind;
  name: string;
  lat: number;
  lon: number;
  country: string | null;
  state: ObservedState;
  href: string | null;
}

export interface GlobeIncident {
  id: string;
  public_id: string;
  title: string;
  severity: Severity;
  status: IncidentStatus;
  countries: string[];
  lat: number | null;
  lon: number | null;
  radius_km: number | null;
}

export interface GlobeLinkEnd {
  lat: number;
  lon: number;
  label: string;
}

export interface GlobeLink {
  from: GlobeLinkEnd;
  to: GlobeLinkEnd;
  kind: "measurement" | "as_path_estimate";
  median_latency_ms: number | null;
  loss_pct: number | null;
  state: ObservedState;
  samples: number;
  /** Optional extension. Without it the position in the array identifies the link. */
  id?: string | undefined;
}

export interface CountryState {
  /** ISO 3166-1 alpha-2. */
  code: string;
  state: ObservedState;
  nodes_online: number;
  asns: number;
  median_latency_ms: number | null;
  loss_pct: number | null;
  ipv6_node_share: number | null;
  incidents: number;
  /** Optional extension. The DNS choropleth shows "no data" for every country without it. */
  dns_median_ms?: number | null | undefined;
}

export interface GlobeBgpEvent {
  at: string;
  kind: string;
  prefix: string;
  origin_asn: number;
  lat: number | null;
  lon: number | null;
  estimated: true;
}

export interface GlobeData {
  cells: ProbeCell[];
  anchors: GlobePoint[];
  incidents: GlobeIncident[];
  links: GlobeLink[];
  facilities: GlobePoint[];
  countries: CountryState[];
  bgp: GlobeBgpEvent[];
}

/** Submarine cable metadata. The package ships none; the layer draws only what is passed. */
export interface GlobeCable {
  id: string;
  name: string;
  /** [lon, lat] pairs. */
  path: [number, number][];
}

/** One "results arrived" event of the live stream (StreamEvent "cell_activity"). */
export interface CellActivity {
  cell_id: string;
  results?: number | undefined;
}

// ---------------------------------------------------------------------------
// Layers
// ---------------------------------------------------------------------------

export type ChoroplethKey = "health" | "latency" | "loss" | "ipv6" | "dns" | "coverage";
export const CHOROPLETH_KEYS: readonly ChoroplethKey[] = ["health", "latency", "loss", "ipv6", "dns", "coverage"];

export type ToggleLayerKey =
  | "nodes"
  | "anchors"
  | "facilities"
  | "targets"
  | "incidents"
  | "links"
  | "bgp"
  | "cables"
  | "daynight";
export const TOGGLE_LAYER_KEYS: readonly ToggleLayerKey[] = [
  "nodes",
  "anchors",
  "facilities",
  "targets",
  "incidents",
  "links",
  "bgp",
  "cables",
  "daynight",
];

export type GlobeLayers = Record<ToggleLayerKey, boolean> & {
  /** One country shading at a time, or none. */
  choropleth: ChoroplethKey | null;
};

export const DEFAULT_LAYERS: GlobeLayers = {
  nodes: true,
  anchors: true,
  facilities: false,
  targets: false,
  incidents: true,
  links: true,
  bgp: false,
  cables: true,
  daynight: true,
  choropleth: null,
};

// ---------------------------------------------------------------------------
// Entities (hover, selection)
// ---------------------------------------------------------------------------

export type EntityType = "cell" | "cluster" | "point" | "incident" | "link" | "country" | "bgp" | "cable";

/** Stable reference to something on the globe. Use it for the `selected` prop. */
export interface EntityRef {
  type: EntityType;
  id: string;
}

export interface ClusterInfo {
  id: string;
  lat: number;
  lon: number;
  /** Number of probe cells merged into the cluster. */
  cells: number;
  nodes: number;
  online: number;
  state: ObservedState;
  /** Node counts by state of the member cells. */
  byState: Record<ObservedState, number>;
}

export interface CountryInfo {
  code: string;
  /** English name from Natural Earth. Localize with Intl.DisplayNames. */
  name: string;
  data: CountryState | null;
}

export type GlobeEntity =
  | { type: "cell"; id: string; lat: number; lon: number; cell: ProbeCell }
  | { type: "cluster"; id: string; lat: number; lon: number; cluster: ClusterInfo }
  | { type: "point"; id: string; lat: number; lon: number; point: GlobePoint }
  | { type: "incident"; id: string; lat: number | null; lon: number | null; incident: GlobeIncident }
  | { type: "link"; id: string; lat: number; lon: number; link: GlobeLink }
  | { type: "country"; id: string; lat: number; lon: number; country: CountryInfo }
  | { type: "bgp"; id: string; lat: number; lon: number; event: GlobeBgpEvent }
  | { type: "cable"; id: string; lat: number; lon: number; cable: GlobeCable };

export interface GlobeViewState {
  lat: number;
  lon: number;
  /** Camera height above the surface in earth radii. */
  altitude: number;
}

export type GlobeQuality = "auto" | "high" | "medium" | "low";
export type GlobeMode = "auto" | "3d" | "2d";

/** Imperative handle of GlobeView, Globe and Map2D. */
export interface GlobeHandle {
  flyTo(target: Partial<GlobeViewState> & { lat: number; lon: number }, options?: { duration?: number }): void;
  resetView(): void;
  zoomBy(factor: number): void;
  getView(): GlobeViewState;
  /** Reads the CSS tokens again, e.g. after a theme change. */
  refreshTheme(): void;
}

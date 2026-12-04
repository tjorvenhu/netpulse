import type { ChoroplethKey, GlobePointKind, IncidentStatus, ObservedState, Severity, ToggleLayerKey } from "./types";

/**
 * Every visible or spoken string of the globe. The defaults are English; the
 * host app passes its translations through the `labels` prop. Placeholders in
 * braces are replaced by the component.
 */
export interface GlobeLabels {
  globeLabel: string;
  mapLabel: string;
  instructions3d: string;
  instructions2d: string;
  scrollHint: string;
  fallbackNote: string;

  position: string;
  utc: string;
  replayTime: string;
  dataAge: string;
  noData: string;
  loading: string;
  demo: string;
  north: string;
  south: string;
  east: string;
  west: string;
  ageSeconds: string;
  ageMinutes: string;
  ageHours: string;
  ageDays: string;

  layers: string;
  layerNames: Record<ToggleLayerKey, string>;
  shading: string;
  shadingNone: string;
  choroplethNames: Record<ChoroplethKey, string>;
  zoomIn: string;
  zoomOut: string;
  resetView: string;
  switchTo2d: string;
  switchTo3d: string;
  legend: string;
  close: string;
  details: string;

  states: Record<ObservedState, string>;
  severities: Record<Severity, string>;
  incidentStatus: Record<IncidentStatus, string>;
  pointKinds: Record<GlobePointKind, string>;
  cell: string;
  cluster: string;
  incident: string;
  link: string;
  linkEstimate: string;
  country: string;
  bgp: string;
  cable: string;

  fieldNodes: string;
  fieldOnline: string;
  fieldCells: string;
  fieldIpv6: string;
  fieldLatency: string;
  fieldLoss: string;
  fieldDns: string;
  fieldSamples: string;
  fieldNetworks: string;
  fieldIncidents: string;
  fieldRadius: string;
  fieldCountries: string;
  fieldStatus: string;
  fieldSeverity: string;
  fieldState: string;
  fieldPrefix: string;
  fieldOrigin: string;
  fieldFrom: string;
  fieldTo: string;
  fieldLastResult: string;
  fieldObserved: string;

  estimateNote: string;
  estimatedPosition: string;
  estimatedShort: string;
  legendIncident: string;
  noValue: string;
  unitMs: string;
  unitPercent: string;
  unitKm: string;
  unitNodes: string;
  legendNoData: string;
  legendNodeSize: string;
  legendEstimate: string;
  legendAbove: string;

  summaryTitle: string;
  summaryCells: string;
  summaryAnchors: string;
  summaryFacilities: string;
  summaryTargets: string;
  summaryLinks: string;
  summaryRouting: string;
  summaryCountries: string;
  summaryShading: string;
  openIncidents: string;
  noOpenIncidents: string;
}

export const DEFAULT_LABELS: GlobeLabels = {
  globeLabel: "Globe of the observed Internet",
  mapLabel: "Map of the observed Internet",
  instructions3d: "Drag or use the arrow keys to rotate. Plus and minus zoom. Home resets the view. Escape clears the selection.",
  instructions2d: "Drag or use the arrow keys to move the map. Plus and minus zoom. Home resets the view. Escape clears the selection.",
  scrollHint: "Click the globe to zoom with the wheel",
  fallbackNote: "3D view is not available on this device. Showing the 2D map.",

  position: "Centre of the view",
  utc: "UTC",
  replayTime: "Replay",
  dataAge: "Data age",
  noData: "No data",
  loading: "Loading data",
  demo: "Demo data",
  north: "N",
  south: "S",
  east: "E",
  west: "W",
  ageSeconds: "{n} s",
  ageMinutes: "{n} min",
  ageHours: "{n} h",
  ageDays: "{n} d",

  layers: "Layers",
  layerNames: {
    nodes: "Probe cells",
    anchors: "Anchors",
    facilities: "Data centers and exchanges",
    targets: "Targets",
    incidents: "Incidents",
    links: "Measured links",
    bgp: "Routing events",
    cables: "Submarine cables",
    daynight: "Day and night",
  },
  shading: "Country shading",
  shadingNone: "None",
  choroplethNames: {
    health: "State",
    latency: "Latency",
    loss: "Packet loss",
    ipv6: "IPv6 share",
    dns: "DNS resolution time",
    coverage: "Coverage",
  },
  zoomIn: "Zoom in",
  zoomOut: "Zoom out",
  resetView: "Reset view",
  switchTo2d: "Switch to 2D map",
  switchTo3d: "Switch to 3D globe",
  legend: "Legend",
  close: "Close",
  details: "Details",

  states: {
    operational: "operational",
    degraded: "degraded",
    outage: "outage",
    unknown: "unknown",
    insufficient_data: "insufficient data",
  },
  severities: {
    informational: "informational",
    minor: "minor",
    moderate: "moderate",
    major: "major",
    critical: "critical",
  },
  incidentStatus: {
    suspected: "suspected",
    investigating: "investigating",
    confirmed: "confirmed",
    monitoring: "monitoring",
    resolved: "resolved",
    false_positive: "false positive",
  },
  pointKinds: {
    anchor: "Anchor",
    datacenter: "Data center",
    ixp: "Internet exchange",
    cloud_region: "Cloud region",
    dns_site: "DNS site",
    target: "Target",
  },
  cell: "Probe cell",
  cluster: "Probe cells, grouped",
  incident: "Incident",
  link: "Measured link",
  linkEstimate: "Estimated path",
  country: "Country",
  bgp: "Routing event",
  cable: "Submarine cable",

  fieldNodes: "Nodes",
  fieldOnline: "Online",
  fieldCells: "Cells",
  fieldIpv6: "IPv6",
  fieldLatency: "Median latency",
  fieldLoss: "Packet loss",
  fieldDns: "DNS resolution",
  fieldSamples: "Samples",
  fieldNetworks: "Networks",
  fieldIncidents: "Open incidents",
  fieldRadius: "Radius",
  fieldCountries: "Countries",
  fieldStatus: "Status",
  fieldSeverity: "Severity",
  fieldState: "State",
  fieldPrefix: "Prefix",
  fieldOrigin: "Origin AS",
  fieldFrom: "From",
  fieldTo: "To",
  fieldLastResult: "Last result",
  fieldObserved: "Observed",

  estimateNote: "Estimated path, not a measured route.",
  estimatedPosition: "Position estimated from the registration country of the origin AS.",
  estimatedShort: "estimated position",
  legendIncident: "Ring: affected area",
  noValue: "no data",
  unitMs: "ms",
  unitPercent: "%",
  unitKm: "km",
  unitNodes: "nodes",
  legendNoData: "No data or insufficient data",
  legendNodeSize: "Size: number of nodes",
  legendEstimate: "Estimated path",
  legendAbove: "over {n}",

  summaryTitle: "Contents of the map",
  summaryCells: "{cells} probe cells with {nodes} nodes, {online} online",
  summaryAnchors: "{n} anchors",
  summaryFacilities: "{n} data centers and Internet exchanges",
  summaryTargets: "{n} targets",
  summaryLinks: "{n} measured links",
  summaryRouting: "{n} routing events",
  summaryCountries: "{n} countries with data",
  summaryShading: "Country shading: {name}",
  openIncidents: "Open incidents",
  noOpenIncidents: "No open incidents",
};

/** Merges translations over the English defaults, one level deep for the record fields. */
export function resolveLabels(overrides: DeepPartial<GlobeLabels> | undefined): GlobeLabels {
  if (!overrides) return DEFAULT_LABELS;
  const result = { ...DEFAULT_LABELS } as Record<string, unknown>;
  for (const [key, value] of Object.entries(overrides)) {
    if (value === undefined) continue;
    const base = result[key];
    result[key] = typeof value === "object" && value !== null && typeof base === "object" ? { ...(base as object), ...value } : value;
  }
  return result as unknown as GlobeLabels;
}

export type DeepPartial<T> = { [K in keyof T]?: T[K] extends object ? Partial<T[K]> | undefined : T[K] | undefined };

/** Replaces {name} placeholders. */
export function fill(template: string, values: Record<string, string | number>): string {
  return template.replace(/\{(\w+)\}/g, (match, name: string) => (name in values ? String(values[name]) : match));
}

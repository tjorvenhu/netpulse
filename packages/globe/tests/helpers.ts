import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { decodeWorld, type World, type WorldTopology } from "../src/core/countries";
import type { GlobeData, GlobeIncident, GlobeLink, GlobePoint, ProbeCell } from "../src/types";

export function loadWorldAsset(detail: "110m" | "50m"): World {
  const file = fileURLToPath(new URL(`../assets/countries-${detail}.json`, import.meta.url));
  return decodeWorld(JSON.parse(readFileSync(file, "utf8")) as WorldTopology);
}

export function cell(id: string, lat: number, lon: number, nodes = 1, extra: Partial<ProbeCell> = {}): ProbeCell {
  return {
    id,
    lat,
    lon,
    country: null,
    nodes,
    online: nodes,
    ipv6: 0,
    network_types: {},
    last_result_age_sec: 5,
    median_latency_ms: 20,
    loss_pct: 0,
    ...extra,
  };
}

export function point(id: string, kind: GlobePoint["kind"], lat: number, lon: number): GlobePoint {
  return { id, kind, name: id, lat, lon, country: null, state: "operational", href: null };
}

export function incident(id: string, lat: number | null, lon: number | null, extra: Partial<GlobeIncident> = {}): GlobeIncident {
  return { id, public_id: id, title: id, severity: "major", status: "confirmed", countries: [], lat, lon, radius_km: 300, ...extra };
}

export function link(id: string, from: [number, number], to: [number, number], extra: Partial<GlobeLink> = {}): GlobeLink {
  return {
    id,
    from: { lat: from[0], lon: from[1], label: "a" },
    to: { lat: to[0], lon: to[1], label: "b" },
    kind: "measurement",
    median_latency_ms: 10,
    loss_pct: 0,
    state: "operational",
    samples: 100,
    ...extra,
  };
}

export function sampleData(): GlobeData {
  return {
    cells: [cell("c1", 50.5, 8.5, 4), cell("c2", 48.5, 2.5, 2), cell("c3", 40.5, -74.5, 9), cell("c4", -33.5, 151.5, 1, { online: 0 })],
    anchors: [point("a1", "anchor", 50.1, 8.7), point("t1", "dns_site", 52.4, 4.9)],
    facilities: [point("f1", "datacenter", 50.2, 8.6), point("f2", "ixp", 52.3, 4.9)],
    incidents: [incident("i1", 39, 34.5, { countries: ["TR"] }), incident("i2", null, null, { countries: ["BR"], status: "suspected" })],
    links: [link("l1", [50.5, 8.5], [52.4, 4.9]), link("l2", [40.5, -74.5], [50.1, 8.7], { kind: "as_path_estimate", state: "degraded" })],
    countries: [
      { code: "DE", state: "operational", nodes_online: 4, asns: 3, median_latency_ms: 18, loss_pct: 0.1, ipv6_node_share: 0.5, incidents: 0 },
      { code: "TR", state: "degraded", nodes_online: 9, asns: 2, median_latency_ms: 80, loss_pct: 2.5, ipv6_node_share: 0.1, incidents: 1 },
      { code: "AU", state: "insufficient_data", nodes_online: 1, asns: 1, median_latency_ms: 30, loss_pct: 0, ipv6_node_share: 0.2, incidents: 0 },
    ],
    bgp: [{ at: "2026-06-21T11:55:00Z", kind: "origin_change", prefix: "198.51.100.0/24", origin_asn: 64500, lat: 35.7, lon: 139.7, estimated: true }],
  };
}

import { describe, expect, it } from "vitest";
import { cellState, clusterCells, clusterGridForAltitude, CLUSTER_LEVELS } from "../src/core/cluster";
import { InstanceTable } from "../src/core/instanceTable";
import { CHOROPLETH_SCALES, classIndex, countryFill, fillAlpha, fillColor, nodeRadiusPx } from "../src/core/scales";
import { arcHeight, buildScene, openIncidents, rankLinks } from "../src/core/scene";
import { FALLBACK_THEME, parseColor } from "../src/core/theme";
import { DEFAULT_LAYERS, type GlobeLayers, type ObservedState } from "../src/types";
import { cell, incident, link, sampleData } from "./helpers";

const options = { clusterDeg: 0, timeMs: Date.parse("2026-06-21T12:00:00Z") };
const layers = (patch: Partial<GlobeLayers>): GlobeLayers => ({ ...DEFAULT_LAYERS, ...patch });

describe("clustering", () => {
  const cells = [
    cell("a", 50.5, 8.5, 3),
    cell("b", 50.6, 8.7, 1),
    cell("c", 51.5, 9.2, 2, { state: "degraded" }),
    cell("d", -33.5, 151.5, 5),
    cell("e", 64.5, -21.5, 1, { online: 0 }),
  ];

  it("preserves the number of cells and nodes", () => {
    for (const grid of [6, 3.5, 2]) {
      const clusters = clusterCells(cells, grid);
      expect(clusters.reduce((sum, cluster) => sum + cluster.cells, 0)).toBe(cells.length);
      expect(clusters.reduce((sum, cluster) => sum + cluster.nodes, 0)).toBe(12);
      expect(clusters.flatMap((cluster) => cluster.members).sort()).toEqual([0, 1, 2, 3, 4]);
    }
  });

  it("merges neighbours and keeps distant cells apart", () => {
    const clusters = clusterCells(cells, 6);
    expect(clusters).toHaveLength(3);
    const europe = clusters.find((cluster) => cluster.cells === 3)!;
    expect(europe.nodes).toBe(6);
    // The position is the node-weighted centre, inside the hull of the members.
    expect(europe.lat).toBeGreaterThan(50.5);
    expect(europe.lat).toBeLessThan(51.5);
    expect(europe.lon).toBeGreaterThan(8.5);
    expect(europe.lon).toBeLessThan(9.2);
  });

  it("takes the state most nodes are in, and the more serious one on a tie", () => {
    const [majority] = clusterCells([cell("a", 10.2, 10.2, 5), cell("b", 10.4, 10.4, 2, { state: "outage" })], 6);
    expect(majority!.state).toBe("operational");
    expect(majority!.byState.outage).toBe(2);
    const [tie] = clusterCells([cell("a", 10.2, 10.2, 2), cell("b", 10.4, 10.4, 2, { state: "degraded" })], 6);
    expect(tie!.state).toBe("degraded");
  });

  it("is independent of the input order", () => {
    const forward = clusterCells(cells, 3.5).map(({ members: _members, ...rest }) => rest);
    const reversed = clusterCells([...cells].reverse(), 3.5).map(({ members: _members, ...rest }) => rest);
    expect(reversed.map((cluster) => cluster.id)).toEqual(forward.map((cluster) => cluster.id));
    reversed.forEach((cluster, i) => {
      expect(cluster.nodes).toBe(forward[i]!.nodes);
      expect(cluster.lat).toBeCloseTo(forward[i]!.lat, 9);
    });
  });

  it("does not make up a state for a cell", () => {
    expect(cellState(cell("a", 0, 0, 3))).toBe("operational");
    expect(cellState(cell("a", 0, 0, 3, { online: 0 }))).toBe("unknown");
    expect(cellState(cell("a", 0, 0, 3, { state: "outage" }))).toBe("outage");
  });

  it("picks coarser grids from further away, without flicker at a threshold", () => {
    expect(clusterGridForAltitude(3)).toBe(6);
    expect(clusterGridForAltitude(1.5)).toBe(3.5);
    expect(clusterGridForAltitude(0.8)).toBe(2);
    expect(clusterGridForAltitude(0.3)).toBe(0);
    const threshold = CLUSTER_LEVELS[0]!.minAltitude;
    // Just past the threshold the current level is kept.
    expect(clusterGridForAltitude(threshold * 0.97, 6)).toBe(6);
    expect(clusterGridForAltitude(threshold * 1.03, 3.5)).toBe(3.5);
    expect(clusterGridForAltitude(threshold * 0.85, 6)).toBe(3.5);
  });
});

describe("instance buffer diffing", () => {
  const write = (item: { key: string; value: number }, out: Float32Array): void => {
    out[0] = item.value;
    out[1] = item.value * 2;
  };
  const key = (item: { key: string }): string => item.key;
  const items = (...pairs: [string, number][]) => pairs.map(([k, value]) => ({ key: k, value }));

  it("reports only what changed", () => {
    const table = new InstanceTable(2, 4);
    expect(table.sync(items(["a", 1], ["b", 2], ["c", 3]), key, write)).toBe(3);
    expect(table.dirty).toEqual([0, 3]);
    expect(table.sync(items(["a", 1], ["b", 2], ["c", 3]), key, write)).toBe(0);
    expect(table.dirty).toEqual([]);
    expect(table.sync(items(["a", 1], ["b", 20], ["c", 3]), key, write)).toBe(1);
    expect(table.dirty).toEqual([1, 2]);
    expect([...table.data.subarray(2, 4)]).toEqual([20, 40]);
  });

  it("keeps slots stable when items are reordered", () => {
    const table = new InstanceTable(2, 4);
    table.sync(items(["a", 1], ["b", 2], ["c", 3]), key, write);
    expect(table.sync(items(["c", 3], ["a", 1], ["b", 2]), key, write)).toBe(0);
    expect(table.slotOf("a")).toBe(0);
    expect(table.slotOf("c")).toBe(2);
  });

  it("fills the hole of a removed item with the last one", () => {
    const table = new InstanceTable(2, 4);
    table.sync(items(["a", 1], ["b", 2], ["c", 3], ["d", 4]), key, write);
    table.sync(items(["a", 1], ["c", 3], ["d", 4]), key, write);
    expect(table.count).toBe(3);
    expect(table.slotOf("b")).toBe(-1);
    expect(table.slotOf("d")).toBe(1);
    expect([...table.data.subarray(2, 4)]).toEqual([4, 8]);
    expect(table.dirty).toEqual([1, 2]);
    table.sync([], key, write);
    expect(table.count).toBe(0);
  });

  it("grows and announces the reallocation", () => {
    const table = new InstanceTable(2, 2);
    const generation = table.generation;
    const many = Array.from({ length: 100 }, (_, i) => ({ key: `k${i}`, value: i }));
    table.sync(many, key, write);
    expect(table.count).toBe(100);
    expect(table.generation).toBeGreaterThan(generation);
    expect(table.data[99 * 2 + 1]).toBe(198);
    // Removing most of them and adding others keeps every key findable.
    table.sync([...many.filter((_, i) => i % 7 === 0), { key: "new", value: -1 }], key, write);
    expect(table.count).toBe(16);
    for (let slot = 0; slot < table.count; slot++) expect(table.slotOf(table.keyAt(slot)!)).toBe(slot);
    expect(table.data[table.slotOf("k98") * 2]).toBe(98);
  });

  it("ignores a duplicate key instead of drawing it twice", () => {
    const table = new InstanceTable(2, 4);
    table.sync(items(["a", 1], ["a", 5], ["b", 2]), key, write);
    expect(table.count).toBe(2);
    expect(table.data[0]).toBe(1);
  });
});

describe("scene from data and layers", () => {
  const data = sampleData();
  const count = (scene: ReturnType<typeof buildScene>, layer: string): number => scene.marks.filter((mark) => mark.layer === layer).length;

  it("draws nothing that is not in the data", () => {
    const empty = buildScene(undefined, DEFAULT_LAYERS, options);
    expect(empty.marks).toHaveLength(0);
    expect(empty.arcs).toHaveLength(0);
    expect(empty.rings).toHaveLength(0);
    expect(empty.empty).toBe(false);
    const nothing = buildScene({ cells: [], anchors: [], incidents: [], links: [], facilities: [], countries: [], bgp: [] }, DEFAULT_LAYERS, options);
    expect(nothing.empty).toBe(true);
  });

  it("switches every layer on and off", () => {
    const all = buildScene(data, layers({ facilities: true, targets: true, bgp: true }), options);
    expect(count(all, "nodes")).toBe(4);
    expect(count(all, "anchors")).toBe(1);
    expect(count(all, "facilities")).toBe(2);
    expect(count(all, "targets")).toBe(1);
    expect(count(all, "incidents")).toBe(1);
    expect(count(all, "bgp")).toBe(1);
    expect(all.rings).toHaveLength(1);
    expect(all.arcs).toHaveLength(2);

    for (const key of ["nodes", "anchors", "facilities", "targets", "bgp"] as const) {
      const scene = buildScene(data, layers({ facilities: true, targets: true, bgp: true, [key]: false }), options);
      expect(count(scene, key)).toBe(0);
      expect(scene.marks.length).toBe(all.marks.length - count(all, key));
    }
    const noIncidents = buildScene(data, layers({ incidents: false }), options);
    expect(noIncidents.rings).toHaveLength(0);
    expect(noIncidents.incidentCountries.size).toBe(0);
    expect(buildScene(data, layers({ links: false }), options).arcs).toHaveLength(0);
    // The counts for the summary do not depend on what is switched on.
    expect(noIncidents.counts.incidents).toBe(2);
    expect(buildScene(data, layers({ nodes: false }), options).counts.nodes).toBe(16);
  });

  it("tints the countries of an incident even when it has no position", () => {
    const scene = buildScene(data, DEFAULT_LAYERS, options);
    expect(scene.incidentCountries.get("TR")).toBe("major");
    expect(scene.incidentCountries.get("BR")).toBe("major");
    expect(scene.rings.map((ring) => ring.key)).toEqual(["incident:i1"]);
    expect(scene.rings[0]!.confirmed).toBe(true);
  });

  it("uses the given radius of an incident and a default by severity otherwise", () => {
    const scene = buildScene({ incidents: [incident("a", 0, 0, { radius_km: 123 }), incident("b", 10, 10, { radius_km: null, severity: "critical" })] }, DEFAULT_LAYERS, options);
    const radius = Object.fromEntries(scene.rings.map((ring) => [ring.key, ring.radiusKm]));
    expect(radius["incident:a"]).toBe(123);
    expect(radius["incident:b"]).toBe(900);
  });

  it("marks estimated paths as estimates", () => {
    const scene = buildScene(data, DEFAULT_LAYERS, options);
    expect(scene.arcs.find((arc) => arc.key === "link:l2")!.estimate).toBe(true);
    expect(scene.arcs.find((arc) => arc.key === "link:l1")!.estimate).toBe(false);
  });

  it("draws cells without data as outlines", () => {
    const scene = buildScene(data, DEFAULT_LAYERS, options);
    const offline = scene.marks.find((mark) => mark.key === "cell:c4")!;
    expect(offline.state).toBe("unknown");
    expect(offline.hollow).toBe(true);
    expect(scene.marks.find((mark) => mark.key === "cell:c1")!.hollow).toBe(false);
  });

  it("replaces cells by clusters and remembers who owns which cell", () => {
    const scene = buildScene(data, DEFAULT_LAYERS, { ...options, clusterDeg: 6 });
    const cluster = scene.marks.find((mark) => mark.ref.type === "cluster")!;
    expect(cluster).toBeDefined();
    expect(scene.cellOwner.get("c1")).toBe(cluster.key);
    expect(scene.marks.filter((mark) => mark.layer === "nodes").length).toBeLessThan(4);
  });

  it("starts and ends arcs on the mark of the node or target at every cluster level", () => {
    const linked = {
      ...data,
      cells: [cell("c1", 50.5, 8.5, 4), cell("c5", 51.0, 9.0, 2), cell("c3", 40.5, -74.5, 9)],
      links: [link("l1", [50.5, 8.5], [52.3, 4.9]), link("l2", [40.5, -74.5], [50.1, 8.7]), link("l3", [51.0, 9.0], [40.5, -74.5])],
    };
    const all = layers({ facilities: true });
    for (const clusterDeg of [0, ...CLUSTER_LEVELS.map((level) => level.gridDeg)]) {
      const scene = buildScene(linked, all, { ...options, clusterDeg });
      const at = (lat: number, lon: number) => scene.marks.filter((mark) => mark.lat === lat && mark.lon === lon);
      expect(scene.arcs).toHaveLength(3);
      for (const arc of scene.arcs) {
        expect(at(arc.fromLat, arc.fromLon), `${arc.key} from, grid ${clusterDeg}`).not.toHaveLength(0);
        expect(at(arc.toLat, arc.toLon), `${arc.key} to, grid ${clusterDeg}`).not.toHaveLength(0);
      }
      if (clusterDeg === 6) {
        // c1 and c5 are merged: both arcs leave from the one cluster mark.
        const cluster = scene.marks.find((mark) => mark.key === scene.cellOwner.get("c5"))!;
        const fromCluster = scene.arcs.filter((arc) => arc.fromLat === cluster.lat && arc.fromLon === cluster.lon);
        expect(fromCluster.map((arc) => arc.ref.id).sort()).toEqual(["l1", "l3"]);
      }
    }
  });

  it("drops routing events that are too old", () => {
    const late = buildScene(data, layers({ bgp: true }), { ...options, timeMs: Date.parse("2026-06-21T13:00:00Z") });
    expect(late.marks.filter((mark) => mark.layer === "bgp")).toHaveLength(0);
  });

  it("draws cables only when they are passed in", () => {
    expect(buildScene(data, DEFAULT_LAYERS, options).cables).toHaveLength(0);
    const cables = [{ id: "x", name: "X", path: [[0, 0], [10, 5]] as [number, number][] }];
    expect(buildScene(data, DEFAULT_LAYERS, { ...options, cables }).cables).toHaveLength(1);
    expect(buildScene(data, layers({ cables: false }), { ...options, cables }).cables).toHaveLength(0);
  });

  it("lists open incidents most severe first", () => {
    const list = openIncidents([
      incident("a", 0, 0, { severity: "minor" }),
      incident("b", 0, 0, { severity: "critical" }),
      incident("c", 0, 0, { status: "resolved" }),
      incident("d", 0, 0, { status: "false_positive" }),
    ]);
    expect(list.map((item) => item.id)).toEqual(["b", "a"]);
  });

  it("raises arcs in proportion to their length", () => {
    expect(arcHeight(Math.PI / 2) - arcHeight(0)).toBeCloseTo((arcHeight(Math.PI) - arcHeight(0)) / 2);
    expect(arcHeight(0.01)).toBeLessThan(0.01);
  });
});

describe("link cap", () => {
  const states: ObservedState[] = [...Array<ObservedState>(90).fill("operational"), ...Array<ObservedState>(8).fill("degraded"), ...Array<ObservedState>(2).fill("outage")];
  const links = states.map((state, i) => link(`l${i}`, [0, i], [10, i], { state, samples: i }));

  it("keeps the mix of states in every prefix", () => {
    const ranked = rankLinks(links);
    expect(ranked).toHaveLength(100);
    expect(new Set(ranked.map((item) => item.index)).size).toBe(100);
    for (const n of [10, 25, 50]) {
      const prefix = ranked.slice(0, n);
      const share = (state: ObservedState): number => prefix.filter((item) => item.link.state === state).length / n;
      expect(share("operational")).toBeGreaterThan(0.75);
      expect(share("degraded")).toBeLessThan(0.21);
    }
  });

  it("shows every state from the start, problems first", () => {
    const first = rankLinks(links).slice(0, 3).map((item) => item.link.state);
    expect(first).toEqual(["outage", "degraded", "operational"]);
  });

  it("prefers measured links with more samples within a state", () => {
    const ranked = rankLinks([
      link("est", [0, 0], [1, 1], { kind: "as_path_estimate", samples: 9999 }),
      link("few", [0, 0], [1, 1], { samples: 5 }),
      link("many", [0, 0], [1, 1], { samples: 500 }),
    ]);
    expect(ranked.map((item) => item.link.id)).toEqual(["many", "few", "est"]);
  });
});

describe("choropleth", () => {
  const base = { code: "XX", nodes_online: 10, asns: 2, median_latency_ms: 60, loss_pct: 0.7, ipv6_node_share: 0.4, incidents: 0 };
  const green = FALLBACK_THEME.ok;

  it("never colors missing or insufficient data", () => {
    for (const key of ["health", "latency", "loss", "ipv6", "dns"] as const) {
      for (const state of ["insufficient_data", "unknown"] as const) {
        const fill = countryFill({ ...base, state, dns_median_ms: 20 }, key);
        expect(fill.kind).toBe("nodata");
        expect(fillColor(FALLBACK_THEME, fill)).toBeNull();
      }
      expect(countryFill(undefined, key).kind).toBe("nodata");
    }
    expect(fillColor(FALLBACK_THEME, countryFill({ ...base, state: "insufficient_data" }, "health"))).not.toBe(green);
  });

  it("shows no data when a value is null, instead of a zero", () => {
    expect(countryFill({ ...base, state: "operational", median_latency_ms: null }, "latency").kind).toBe("nodata");
    expect(countryFill({ ...base, state: "operational" }, "dns").kind).toBe("nodata");
    expect(countryFill({ ...base, state: "operational", dns_median_ms: 30 }, "dns")).toEqual({ kind: "class", index: 2, value: 30 });
  });

  it("classes values by the breaks of the legend", () => {
    expect(classIndex(10, CHOROPLETH_SCALES.latency.breaks)).toBe(0);
    expect(classIndex(25, CHOROPLETH_SCALES.latency.breaks)).toBe(0);
    expect(classIndex(26, CHOROPLETH_SCALES.latency.breaks)).toBe(1);
    expect(classIndex(1000, CHOROPLETH_SCALES.latency.breaks)).toBe(5);
    expect(countryFill({ ...base, state: "operational" }, "ipv6")).toEqual({ kind: "class", index: 3, value: 40 });
    expect(countryFill({ ...base, state: "insufficient_data", nodes_online: 2 }, "coverage")).toEqual({ kind: "class", index: 1, value: 2 });
  });

  it("maps states to their tokens", () => {
    expect(fillColor(FALLBACK_THEME, countryFill({ ...base, state: "operational" }, "health"))).toBe(FALLBACK_THEME.ok);
    expect(fillColor(FALLBACK_THEME, countryFill({ ...base, state: "degraded" }, "health"))).toBe(FALLBACK_THEME.warn);
    expect(fillColor(FALLBACK_THEME, countryFill({ ...base, state: "outage" }, "health"))).toBe(FALLBACK_THEME.crit);
  });

  it("keeps operational countries quieter than problems", () => {
    expect(fillAlpha({ kind: "state", state: "operational" })).toBeLessThan(fillAlpha({ kind: "state", state: "degraded" }));
    expect(fillAlpha({ kind: "state", state: "outage" })).toBe(fillAlpha({ kind: "state", state: "degraded" }));
  });

  it("sizes node discs by the square root of the node count", () => {
    const r = (n: number): number => nodeRadiusPx(n);
    expect(r(4) - r(1)).toBeCloseTo(r(9) - r(4));
    expect(r(100)).toBeGreaterThan(r(10));
    expect(r(1e6)).toBe(r(1e7));
  });
});

describe("token colors", () => {
  it("parses the notations the tokens use", () => {
    expect(parseColor("#ff0000")).toEqual([1, 0, 0, 1]);
    expect(parseColor("#f00")).toEqual([1, 0, 0, 1]);
    expect(parseColor("rgb(0, 128, 255)")![2]).toBeCloseTo(1);
    expect(parseColor("rgba(0, 0, 0, 0.5)")![3]).toBeCloseTo(0.5);
    expect(parseColor("not a color")).toBeNull();
  });
});

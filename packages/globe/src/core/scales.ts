import type { ChoroplethKey, CountryState, ObservedState, Severity } from "../types";
import type { GlobeTheme, Rgba } from "./theme";

export type ChoroplethUnit = "state" | "ms" | "percent" | "nodes";

export interface ChoroplethScale {
  key: ChoroplethKey;
  unit: ChoroplethUnit;
  /**
   * Upper bounds of the first five classes; the sixth class is everything
   * above. Classed rather than continuous so that a color can be read back
   * from the legend. Empty for the state scale.
   */
  breaks: readonly number[];
}

export const CHOROPLETH_SCALES: Record<ChoroplethKey, ChoroplethScale> = {
  health: { key: "health", unit: "state", breaks: [] },
  latency: { key: "latency", unit: "ms", breaks: [25, 50, 100, 150, 250] },
  loss: { key: "loss", unit: "percent", breaks: [0.1, 0.5, 1, 2, 5] },
  ipv6: { key: "ipv6", unit: "percent", breaks: [10, 20, 35, 50, 70] },
  dns: { key: "dns", unit: "ms", breaks: [10, 20, 40, 80, 160] },
  coverage: { key: "coverage", unit: "nodes", breaks: [1, 4, 9, 24, 49] },
};

export type CountryFill =
  | { kind: "state"; state: "operational" | "degraded" | "outage" }
  | { kind: "class"; index: number; value: number }
  /** Drawn with the neutral hatch. Never a color of the scale. */
  | { kind: "nodata"; reason: ObservedState | "missing" };

/** The numeric value a choropleth shows for a country, null when there is none. */
export function choroplethValue(country: CountryState, key: ChoroplethKey): number | null {
  switch (key) {
    case "latency":
      return country.median_latency_ms;
    case "loss":
      return country.loss_pct;
    case "ipv6":
      return country.ipv6_node_share === null ? null : country.ipv6_node_share * 100;
    case "dns":
      return country.dns_median_ms ?? null;
    case "coverage":
      return country.nodes_online > 0 ? country.nodes_online : null;
    case "health":
      return null;
  }
}

export function classIndex(value: number, breaks: readonly number[]): number {
  for (let i = 0; i < breaks.length; i++) if (value <= breaks[i]!) return i;
  return breaks.length;
}

/**
 * How a country is filled for a choropleth. A country without a record, with
 * a null value, or whose state says that the data is not sufficient, is
 * "nodata". Coverage is the exception to the last rule: it shows how many
 * nodes there are, which is exactly what an insufficient country needs.
 */
export function countryFill(country: CountryState | undefined, key: ChoroplethKey): CountryFill {
  if (!country) return { kind: "nodata", reason: "missing" };
  if (key === "health") {
    if (country.state === "operational" || country.state === "degraded" || country.state === "outage") {
      return { kind: "state", state: country.state };
    }
    return { kind: "nodata", reason: country.state };
  }
  if (key !== "coverage" && (country.state === "insufficient_data" || country.state === "unknown")) {
    return { kind: "nodata", reason: country.state };
  }
  const value = choroplethValue(country, key);
  if (value === null || !Number.isFinite(value)) return { kind: "nodata", reason: "missing" };
  return { kind: "class", index: classIndex(value, CHOROPLETH_SCALES[key].breaks), value };
}

export function fillColor(theme: GlobeTheme, fill: CountryFill): Rgba | null {
  if (fill.kind === "state") {
    return fill.state === "operational" ? theme.ok : fill.state === "degraded" ? theme.warn : theme.crit;
  }
  if (fill.kind === "class") return theme.seq[Math.min(theme.seq.length - 1, fill.index)] ?? null;
  return null;
}

/**
 * Opacity of a country fill. The state scale covers most of the world in
 * "operational", so that state stays quiet and the problems stand out.
 */
export function fillAlpha(fill: CountryFill): number {
  if (fill.kind === "state") return fill.state === "operational" ? 0.34 : 0.6;
  return 0.66;
}

/** Ring radius used when an incident has no radius of its own. */
export const DEFAULT_INCIDENT_RADIUS_KM: Record<Severity, number> = {
  informational: 150,
  minor: 250,
  moderate: 400,
  major: 650,
  critical: 900,
};

/** Radius of a node disc in CSS pixels: square root of the node count, clamped. */
export function nodeRadiusPx(nodes: number): number {
  return Math.min(10, 1.7 + 0.62 * Math.sqrt(Math.max(0, nodes)));
}

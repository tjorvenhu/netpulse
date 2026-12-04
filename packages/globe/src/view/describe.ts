import { cellState } from "../core/cluster";
import { DEFAULT_INCIDENT_RADIUS_KM } from "../core/scales";
import { fill, type GlobeLabels } from "../labels";
import type { GlobeEntity, ObservedState, Severity } from "../types";

export interface EntityDescription {
  /** What kind of thing this is, e.g. "Probe cell". */
  kind: string;
  title: string;
  state: ObservedState | null;
  severity: Severity | null;
  rows: { label: string; value: string; missing?: boolean }[];
  /** A caveat that must stay visible, e.g. that a path is an estimate. */
  note: string | null;
  href: string | null;
}

export interface Formatters {
  number(value: number, digits?: number): string;
  countryName(code: string, fallback: string): string;
}

export function createFormatters(locale: string): Formatters {
  const cache = new Map<number, Intl.NumberFormat>();
  let regions: Intl.DisplayNames | null = null;
  try {
    regions = new Intl.DisplayNames([locale], { type: "region" });
  } catch {
    regions = null;
  }
  return {
    number(value, digits = 0) {
      let format = cache.get(digits);
      if (!format) {
        format = new Intl.NumberFormat(locale, { maximumFractionDigits: digits });
        cache.set(digits, format);
      }
      return format.format(value);
    },
    countryName(code, fallback) {
      if (!/^[A-Z]{2}$/.test(code)) return fallback;
      try {
        return regions?.of(code) ?? fallback;
      } catch {
        return fallback;
      }
    },
  };
}

export function formatAge(seconds: number, labels: GlobeLabels): string {
  const s = Math.max(0, Math.round(seconds));
  if (s < 120) return fill(labels.ageSeconds, { n: s });
  if (s < 7200) return fill(labels.ageMinutes, { n: Math.round(s / 60) });
  if (s < 172_800) return fill(labels.ageHours, { n: Math.round(s / 3600) });
  return fill(labels.ageDays, { n: Math.round(s / 86_400) });
}

/**
 * Text content of a tooltip or selection card. A value that was not measured
 * is reported as missing and shown as "no data". It is never shown as zero.
 */
export function describeEntity(entity: GlobeEntity, labels: GlobeLabels, format: Formatters, hrefFor: (entity: GlobeEntity) => string | null): EntityDescription {
  const rows: EntityDescription["rows"] = [];
  const value = (label: string, amount: number | null | undefined, unit: string, digits = 0): void => {
    if (amount === null || amount === undefined || !Number.isFinite(amount)) rows.push({ label, value: labels.noValue, missing: true });
    else rows.push({ label, value: `${format.number(amount, digits)}${unit ? ` ${unit}` : ""}` });
  };
  const text = (label: string, content: string): void => void rows.push({ label, value: content });
  const base = { rows, note: null, href: hrefFor(entity), state: null, severity: null } satisfies Partial<EntityDescription>;

  switch (entity.type) {
    case "cell": {
      const { cell } = entity;
      text(labels.fieldNodes, `${format.number(cell.online)} / ${format.number(cell.nodes)} ${labels.fieldOnline.toLowerCase()}`);
      value(labels.fieldLatency, cell.median_latency_ms, labels.unitMs, 1);
      value(labels.fieldLoss, cell.loss_pct, labels.unitPercent, 2);
      if (cell.nodes > 0) value(labels.fieldIpv6, (cell.ipv6 / cell.nodes) * 100, labels.unitPercent);
      if (cell.last_result_age_sec === null) rows.push({ label: labels.fieldLastResult, value: labels.noValue, missing: true });
      else text(labels.fieldLastResult, formatAge(cell.last_result_age_sec, labels));
      const title = cell.country ? format.countryName(cell.country, cell.country) : labels.cell;
      return { ...base, kind: labels.cell, title, state: cellState(cell) };
    }
    case "cluster": {
      const { cluster } = entity;
      text(labels.fieldCells, format.number(cluster.cells));
      text(labels.fieldNodes, `${format.number(cluster.online)} / ${format.number(cluster.nodes)} ${labels.fieldOnline.toLowerCase()}`);
      for (const state of ["degraded", "outage", "unknown", "insufficient_data"] as const) {
        if (cluster.byState[state] > 0) text(labels.states[state], `${format.number(cluster.byState[state])} ${labels.unitNodes}`);
      }
      return { ...base, kind: labels.cluster, title: `${format.number(cluster.nodes)} ${labels.unitNodes}`, state: cluster.state };
    }
    case "point": {
      const { point } = entity;
      if (point.country) text(labels.country, format.countryName(point.country, point.country));
      return { ...base, kind: labels.pointKinds[point.kind], title: point.name, state: point.state };
    }
    case "incident": {
      const { incident } = entity;
      text(labels.fieldStatus, labels.incidentStatus[incident.status]);
      if (incident.countries.length > 0) {
        const names = incident.countries.slice(0, 4).map((code) => format.countryName(code, code));
        const more = incident.countries.length - names.length;
        text(labels.fieldCountries, more > 0 ? `${names.join(", ")} +${more}` : names.join(", "));
      }
      if (incident.lat !== null && incident.lon !== null) {
        value(labels.fieldRadius, incident.radius_km ?? DEFAULT_INCIDENT_RADIUS_KM[incident.severity], labels.unitKm);
      }
      return { ...base, kind: `${labels.incident} ${incident.public_id}`, title: incident.title, severity: incident.severity };
    }
    case "link": {
      const { link } = entity;
      text(labels.fieldFrom, link.from.label);
      text(labels.fieldTo, link.to.label);
      value(labels.fieldLatency, link.median_latency_ms, labels.unitMs, 1);
      value(labels.fieldLoss, link.loss_pct, labels.unitPercent, 2);
      text(labels.fieldSamples, format.number(link.samples));
      const estimate = link.kind === "as_path_estimate";
      return {
        ...base,
        kind: estimate ? labels.linkEstimate : labels.link,
        title: `${link.from.label} → ${link.to.label}`,
        state: link.state,
        note: estimate ? labels.estimateNote : null,
      };
    }
    case "country": {
      const { country } = entity;
      const record = country.data;
      if (record) {
        text(labels.fieldNodes, `${format.number(record.nodes_online)} ${labels.fieldOnline.toLowerCase()}`);
        text(labels.fieldNetworks, format.number(record.asns));
        value(labels.fieldLatency, record.median_latency_ms, labels.unitMs, 1);
        value(labels.fieldLoss, record.loss_pct, labels.unitPercent, 2);
        value(labels.fieldIpv6, record.ipv6_node_share === null ? null : record.ipv6_node_share * 100, labels.unitPercent);
        if (record.dns_median_ms !== undefined) value(labels.fieldDns, record.dns_median_ms, labels.unitMs, 1);
        if (record.incidents > 0) text(labels.fieldIncidents, format.number(record.incidents));
      } else {
        rows.push({ label: labels.fieldObserved, value: labels.noValue, missing: true });
      }
      return { ...base, kind: labels.country, title: format.countryName(country.code, country.name), state: record ? record.state : null };
    }
    case "bgp": {
      const { event } = entity;
      text(labels.fieldPrefix, event.prefix);
      text(labels.fieldOrigin, `AS${event.origin_asn}`);
      return { ...base, kind: labels.bgp, title: event.kind.replace(/_/g, " "), note: labels.estimatedPosition };
    }
    case "cable":
      return { ...base, kind: labels.cable, title: entity.cable.name };
  }
}

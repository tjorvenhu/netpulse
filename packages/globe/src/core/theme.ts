import type { ObservedState, Severity } from "../types";

/** RGBA in 0..1, sRGB encoded (the values CSS uses). */
export type Rgba = readonly [number, number, number, number];

/**
 * Parses the CSS color syntaxes that design tokens use: hex in 3, 4, 6 or 8
 * digits, rgb()/rgba() with commas or spaces, an optional alpha after a
 * slash, numbers or percentages. Returns null for anything else.
 */
export function parseColor(input: string): Rgba | null {
  const value = input.trim().toLowerCase();
  if (value.startsWith("#")) {
    const hex = value.slice(1);
    if (!/^[0-9a-f]+$/.test(hex)) return null;
    if (hex.length === 3 || hex.length === 4) {
      const digits = [...hex].map((c) => parseInt(c + c, 16) / 255);
      return [digits[0]!, digits[1]!, digits[2]!, digits[3] ?? 1];
    }
    if (hex.length === 6 || hex.length === 8) {
      const part = (i: number): number => parseInt(hex.slice(i, i + 2), 16) / 255;
      return [part(0), part(2), part(4), hex.length === 8 ? part(6) : 1];
    }
    return null;
  }
  const match = /^rgba?\(([^)]+)\)$/.exec(value);
  if (!match) return null;
  const [channels, alphaPart] = match[1]!.split("/");
  const parts = channels!.split(/[\s,]+/).filter(Boolean);
  let alphaText = alphaPart?.trim();
  if (!alphaText && parts.length === 4) alphaText = parts.pop();
  if (parts.length !== 3) return null;
  const channel = (text: string): number => (text.endsWith("%") ? parseFloat(text) / 100 : parseFloat(text) / 255);
  const alpha = alphaText === undefined ? 1 : alphaText.endsWith("%") ? parseFloat(alphaText) / 100 : parseFloat(alphaText);
  const rgba: Rgba = [channel(parts[0]!), channel(parts[1]!), channel(parts[2]!), alpha];
  return rgba.every((n) => Number.isFinite(n)) ? rgba : null;
}

export function mixColor(a: Rgba, b: Rgba, t: number): Rgba {
  return [a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, a[2] + (b[2] - a[2]) * t, a[3] + (b[3] - a[3]) * t];
}

export function withAlpha(color: Rgba, alpha: number): Rgba {
  return [color[0], color[1], color[2], alpha];
}

export function toCss(color: Rgba, alphaScale = 1): string {
  const c = (n: number): number => Math.round(Math.min(1, Math.max(0, n)) * 255);
  return `rgb(${c(color[0])} ${c(color[1])} ${c(color[2])} / ${Math.min(1, Math.max(0, color[3] * alphaScale)).toFixed(3)})`;
}

/** Every color the globe draws with. Read from the design tokens at runtime. */
export interface GlobeTheme {
  space: Rgba;
  bg: Rgba;
  surface: Rgba;
  surface3: Rgba;
  line: Rgba;
  lineStrong: Rgba;
  text: Rgba;
  text2: Rgba;
  text3: Rgba;
  atmosphere: Rgba;
  border: Rgba;
  graticule: Rgba;
  node: Rgba;
  link: Rgba;
  incident: Rgba;
  critical: Rgba;
  ok: Rgba;
  warn: Rgba;
  crit: Rgba;
  info: Rgba;
  unknown: Rgba;
  noData: Rgba;
  severity: Record<Severity, Rgba>;
  /** Sequential ramp, dark to bright. */
  seq: readonly Rgba[];
}

const hex = (value: string): Rgba => parseColor(value) ?? [0, 0, 0, 1];

/**
 * Fallbacks, used only when a token is missing (the stylesheet has not
 * loaded, or the globe runs outside the design system). They mirror
 * packages/ui/src/tokens.css.
 */
export const FALLBACK_THEME: GlobeTheme = {
  space: hex("#05090e"),
  bg: hex("#080d13"),
  surface: hex("#101822"),
  surface3: hex("#1b2735"),
  line: hex("#1c2836"),
  lineStrong: hex("#2a3a4c"),
  text: hex("#e9eef4"),
  text2: hex("#a3b2c2"),
  text3: hex("#7d90a4"),
  atmosphere: hex("#5fb8e6"),
  border: hex("rgb(190 214 235 / 0.28)"),
  graticule: hex("rgb(190 214 235 / 0.06)"),
  node: hex("#54e6b0"),
  link: hex("#7fe0c4"),
  incident: hex("#f0a45c"),
  critical: hex("#f07a70"),
  ok: hex("#3fd9a4"),
  warn: hex("#e8b65c"),
  crit: hex("#ea6f74"),
  info: hex("#6aaef0"),
  unknown: hex("#7a8796"),
  noData: hex("#1b2735"),
  severity: {
    informational: hex("#6aaef0"),
    minor: hex("#d9c56a"),
    moderate: hex("#e8a85c"),
    major: hex("#ea8262"),
    critical: hex("#ea6f74"),
  },
  seq: [hex("#12303a"), hex("#17505a"), hex("#1f7474"), hex("#2f9c88"), hex("#57c59a"), hex("#9be6b4")],
};

export const THEME_TOKENS: Record<Exclude<keyof GlobeTheme, "severity" | "seq">, string> = {
  space: "--np-globe-space",
  bg: "--np-bg",
  surface: "--np-surface",
  surface3: "--np-surface-3",
  line: "--np-line",
  lineStrong: "--np-line-strong",
  text: "--np-text",
  text2: "--np-text-2",
  text3: "--np-text-3",
  atmosphere: "--np-globe-atmosphere",
  border: "--np-globe-border",
  graticule: "--np-globe-graticule",
  node: "--np-globe-node",
  link: "--np-globe-link",
  incident: "--np-globe-incident",
  critical: "--np-globe-critical",
  ok: "--np-ok",
  warn: "--np-warn",
  crit: "--np-crit",
  info: "--np-info",
  unknown: "--np-unknown",
  noData: "--np-chart-nodata",
};

const SEVERITIES: readonly Severity[] = ["informational", "minor", "moderate", "major", "critical"];

/** Reads the theme from the CSS custom properties that apply to `element`. */
export function readTheme(element: Element | null): GlobeTheme {
  if (!element || typeof getComputedStyle !== "function") return FALLBACK_THEME;
  const style = getComputedStyle(element);
  const read = (token: string, fallback: Rgba): Rgba => {
    const raw = style.getPropertyValue(token);
    return (raw && parseColor(raw)) || fallback;
  };
  const theme = { ...FALLBACK_THEME } as { -readonly [K in keyof GlobeTheme]: GlobeTheme[K] };
  for (const key of Object.keys(THEME_TOKENS) as (keyof typeof THEME_TOKENS)[]) {
    theme[key] = read(THEME_TOKENS[key], FALLBACK_THEME[key]);
  }
  const severity = { ...FALLBACK_THEME.severity };
  for (const level of SEVERITIES) severity[level] = read(`--np-sev-${level}`, FALLBACK_THEME.severity[level]);
  theme.severity = severity;
  theme.seq = FALLBACK_THEME.seq.map((fallback, index) => read(`--np-seq-${index + 1}`, fallback));
  return theme;
}

/** Color of a mark for an observed state. `kind` picks the hue used for "operational". */
export function stateColor(theme: GlobeTheme, state: ObservedState, kind: "node" | "link" | "entity" = "entity"): Rgba {
  switch (state) {
    case "operational":
      return kind === "node" ? theme.node : kind === "link" ? theme.link : theme.ok;
    case "degraded":
      return theme.warn;
    case "outage":
      return theme.critical;
    default:
      return theme.unknown;
  }
}

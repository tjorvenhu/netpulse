import { forwardRef, useEffect, useId, useImperativeHandle, useRef, useState, type ReactNode } from "react";
import { Layers } from "lucide-react";
import { formatLatLon } from "../core/geo";
import { CHOROPLETH_SCALES } from "../core/scales";
import { openIncidents, type SceneCounts } from "../core/scene";
import { fill, type GlobeLabels } from "../labels";
import type { LinkComponent } from "../props";
import { CHOROPLETH_KEYS, type ChoroplethKey, type GlobeData, type GlobeLayers, type ObservedState, type Severity, type ToggleLayerKey } from "../types";
import { formatAge, type EntityDescription, type Formatters } from "./describe";
import styles from "./frame.module.css";

// ---------------------------------------------------------------------------
// Glyphs: every state and every kind of mark has a shape, not only a color
// ---------------------------------------------------------------------------

const STATE_CLASS: Record<ObservedState, string> = {
  operational: "cOk",
  degraded: "cWarn",
  outage: "cCritFill",
  unknown: "cUnknown",
  insufficient_data: "cUnknown",
};

/** Shape per state as in the design concept: disc, triangle, diamond, hollow circle, hatched circle. */
export function StateGlyph({ state, size = 10 }: { state: ObservedState; size?: number }): ReactNode {
  const hatchId = useId();
  let shape: ReactNode;
  switch (state) {
    case "operational":
      shape = <circle cx="6" cy="6" r="4.5" fill="currentColor" />;
      break;
    case "degraded":
      shape = <path d="M6 1.2 11 10.5H1Z" fill="currentColor" />;
      break;
    case "outage":
      shape = <path d="M6 0.8 11.2 6 6 11.2 0.8 6Z" fill="currentColor" />;
      break;
    case "unknown":
      shape = <circle cx="6" cy="6" r="4" fill="none" stroke="currentColor" strokeWidth="1.5" />;
      break;
    case "insufficient_data":
      shape = (
        <>
          <defs>
            <pattern id={hatchId} width="3" height="3" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
              <rect width="1.2" height="3" fill="currentColor" />
            </pattern>
          </defs>
          <circle cx="6" cy="6" r="4.4" fill={`url(#${hatchId})`} stroke="currentColor" strokeWidth="1" />
        </>
      );
      break;
  }
  return (
    <svg className={styles[STATE_CLASS[state]]} width={size} height={size} viewBox="0 0 12 12" aria-hidden="true" focusable="false">
      {shape}
    </svg>
  );
}

type MarkGlyphKind = "disc" | "square" | "squareHollow" | "diamond" | "triangle" | "triangleFilled" | "cross" | "ring" | "line" | "dashed" | "hatch";

export function MarkGlyph({ kind, className }: { kind: MarkGlyphKind; className: string | undefined }): ReactNode {
  const hatchId = useId();
  const stroke = { fill: "none", stroke: "currentColor", strokeWidth: 1.4 } as const;
  let shape: ReactNode;
  switch (kind) {
    case "disc":
      shape = <circle cx="7" cy="7" r="4" fill="currentColor" />;
      break;
    case "square":
      shape = <rect x="3" y="3" width="8" height="8" fill="currentColor" />;
      break;
    case "squareHollow":
      shape = <rect x="3.7" y="3.7" width="6.6" height="6.6" {...stroke} />;
      break;
    case "diamond":
      shape = <path d="M7 2 12 7 7 12 2 7Z" {...stroke} />;
      break;
    case "triangle":
      shape = <path d="M7 2.6 11.8 11H2.2Z" {...stroke} />;
      break;
    case "triangleFilled":
      shape = <path d="M7 2.2 12 11H2Z" fill="currentColor" />;
      break;
    case "cross":
      shape = <path d="M7 2v10M2 7h10" {...stroke} strokeWidth={2} />;
      break;
    case "ring":
      shape = <circle cx="7" cy="7" r="5" {...stroke} />;
      break;
    case "line":
      shape = <path d="M1 10C4 3 10 3 13 10" {...stroke} />;
      break;
    case "dashed":
      shape = <path d="M1 10C4 3 10 3 13 10" {...stroke} strokeDasharray="2.2 2.2" />;
      break;
    case "hatch":
      shape = (
        <>
          <defs>
            <pattern id={hatchId} width="3.2" height="3.2" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
              <rect width="1" height="3.2" fill="currentColor" />
            </pattern>
          </defs>
          <rect x="1" y="3" width="12" height="8" rx="1" className={styles["hatchGround"]} fill="currentColor" />
          <rect x="1" y="3" width="12" height="8" rx="1" fill={`url(#${hatchId})`} />
        </>
      );
      break;
  }
  return (
    <svg className={className} width="14" height="14" viewBox="0 0 14 14" aria-hidden="true" focusable="false">
      {shape}
    </svg>
  );
}

// ---------------------------------------------------------------------------
// Readout
// ---------------------------------------------------------------------------

export interface ReadoutHandle {
  setView(lat: number, lon: number): void;
}

export interface ReadoutProps {
  labels: GlobeLabels;
  /** Fixed time (replay), or null to follow the clock. */
  timeMs: number | null;
  /** Timestamp of the newest data, null when there is none, undefined when unknown. */
  dataTimeMs: number | null | undefined;
  status: "loading" | "empty" | "ok";
  demo: boolean;
}

function pad(value: number): string {
  return String(value).padStart(2, "0");
}

function formatClock(ms: number, withDate: boolean): string {
  const date = new Date(ms);
  const time = `${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())}:${pad(date.getUTCSeconds())}`;
  return withDate ? `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())} ${time}` : time;
}

/** Camera position, clock and data age, set like the legend of a scientific figure. */
export const Readout = forwardRef<ReadoutHandle, ReadoutProps>(function Readout({ labels, timeMs, dataTimeMs, status, demo }, ref) {
  const positionRef = useRef<HTMLElement>(null);
  const [now, setNow] = useState<number | null>(null);

  useImperativeHandle(
    ref,
    () => ({
      setView(lat, lon) {
        // Written directly: this runs on every frame while the globe moves.
        if (positionRef.current) {
          positionRef.current.textContent = formatLatLon(lat, lon, { n: labels.north, s: labels.south, e: labels.east, w: labels.west });
        }
      },
    }),
    [labels],
  );

  useEffect(() => {
    // The clock starts after hydration, so server and client render the same markup.
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);

  const shown = timeMs ?? now;
  const reference = timeMs ?? now;
  const age = dataTimeMs !== null && dataTimeMs !== undefined && reference !== null ? (reference - dataTimeMs) / 1000 : null;

  return (
    <dl className={styles["readout"]} data-globe-readout="">
      <div className={styles["readoutRow"]}>
        <dt className={styles["srOnly"]}>{labels.position}</dt>
        <dd ref={positionRef}>{" "}</dd>
      </div>
      <div className={styles["readoutRow"]}>
        <dt>{timeMs === null ? labels.utc : labels.replayTime}</dt>
        <dd>{shown === null ? " " : formatClock(shown, timeMs !== null)}</dd>
      </div>
      {dataTimeMs !== undefined && (
        <div className={styles["readoutRow"]}>
          <dt>{labels.dataAge}</dt>
          <dd>{age === null ? labels.noValue : formatAge(age, labels)}</dd>
        </div>
      )}
      {status !== "ok" && <div className={styles["readoutNote"]}>{status === "loading" ? labels.loading : labels.noData}</div>}
      {demo && <div className={styles["demoTag"]}>{labels.demo}</div>}
    </dl>
  );
});

// ---------------------------------------------------------------------------
// Layer menu
// ---------------------------------------------------------------------------

export interface LayerMenuProps {
  labels: GlobeLabels;
  layers: GlobeLayers;
  onChange(layers: GlobeLayers): void;
  /** Layers offered. Cables only appear when cable data was passed, day and night only on the globe. */
  available: readonly ToggleLayerKey[];
  /** The legend makes room while the menu is open. */
  onOpenChange?(open: boolean): void;
}

export function LayerMenu({ labels, layers, onChange, available, onOpenChange }: LayerMenuProps): ReactNode {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    onOpenChange?.(open);
  }, [open, onOpenChange]);
  const anchorRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const panelId = useId();
  const groupName = useId();

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: PointerEvent): void => {
      if (!anchorRef.current?.contains(event.target as Node)) setOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent): void => {
      if (event.key !== "Escape") return;
      event.stopPropagation();
      setOpen(false);
      buttonRef.current?.focus();
    };
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown, true);
    anchorRef.current?.querySelector("input")?.focus();
    return () => {
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown, true);
    };
  }, [open]);

  const setChoropleth = (key: ChoroplethKey | null): void => onChange({ ...layers, choropleth: key });

  return (
    <div className={styles["popoverAnchor"]} ref={anchorRef}>
      <button
        ref={buttonRef}
        type="button"
        className={styles["button"]}
        aria-label={labels.layers}
        title={labels.layers}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        onClick={() => setOpen((value) => !value)}
      >
        <Layers aria-hidden="true" />
      </button>
      {open && (
        <div id={panelId} role="dialog" aria-label={labels.layers} className={`${styles["panel"]} ${styles["layerPanel"]}`}>
          <fieldset className={styles["fieldset"]}>
            <legend className={styles["panelHeading"]}>{labels.layers}</legend>
            {available.map((key) => (
              <label key={key} className={styles["option"]}>
                <input type="checkbox" checked={layers[key]} onChange={(event) => onChange({ ...layers, [key]: event.target.checked })} />
                {labels.layerNames[key]}
              </label>
            ))}
          </fieldset>
          <fieldset className={styles["fieldset"]}>
            <legend className={styles["panelHeading"]}>{labels.shading}</legend>
            <label className={styles["option"]}>
              <input type="radio" name={groupName} checked={layers.choropleth === null} onChange={() => setChoropleth(null)} />
              {labels.shadingNone}
            </label>
            {CHOROPLETH_KEYS.map((key) => (
              <label key={key} className={styles["option"]}>
                <input type="radio" name={groupName} checked={layers.choropleth === key} onChange={() => setChoropleth(key)} />
                {labels.choroplethNames[key]}
              </label>
            ))}
          </fieldset>
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Legend
// ---------------------------------------------------------------------------

const SEVERITIES: readonly Severity[] = ["informational", "minor", "moderate", "major", "critical"];
const SEQ_CLASSES = ["bgSeq1", "bgSeq2", "bgSeq3", "bgSeq4", "bgSeq5", "bgSeq6"] as const;

function unitLabel(key: ChoroplethKey, labels: GlobeLabels): string {
  const unit = CHOROPLETH_SCALES[key].unit;
  return unit === "ms" ? labels.unitMs : unit === "percent" ? labels.unitPercent : unit === "nodes" ? labels.unitNodes : "";
}

export interface LegendProps {
  labels: GlobeLabels;
  layers: GlobeLayers;
  counts: SceneCounts;
  format: Formatters;
  hasCables: boolean;
}

/** Explains what is on the map right now: only layers that are switched on and have data. */
export function Legend({ labels, layers, counts, format, hasCables }: LegendProps): ReactNode {
  const items: ReactNode[] = [];
  const item = (key: string, glyph: ReactNode, text: string): void => {
    items.push(
      <li key={key} className={styles["legendItem"]}>
        {glyph}
        <span>{text}</span>
      </li>,
    );
  };
  if (layers.nodes && counts.cells > 0) item("nodes", <MarkGlyph kind="disc" className={styles["cNode"]} />, labels.layerNames.nodes);
  if (layers.anchors && counts.anchors > 0) item("anchors", <MarkGlyph kind="square" className={styles["cOk"]} />, labels.layerNames.anchors);
  if (layers.facilities && counts.facilities > 0) {
    item("dc", <MarkGlyph kind="squareHollow" className={styles["cOk"]} />, labels.pointKinds.datacenter);
    item("ixp", <MarkGlyph kind="diamond" className={styles["cOk"]} />, labels.pointKinds.ixp);
  }
  if (layers.targets && counts.targets > 0) item("targets", <MarkGlyph kind="triangle" className={styles["cOk"]} />, labels.layerNames.targets);
  if (layers.links && counts.links > 0) {
    item("links", <MarkGlyph kind="line" className={styles["cLink"]} />, labels.link);
    item("estimate", <MarkGlyph kind="dashed" className={styles["cLink"]} />, labels.legendEstimate);
  }
  if (layers.bgp && counts.bgp > 0) item("bgp", <MarkGlyph kind="cross" className={styles["cInfo"]} />, `${labels.bgp} (${labels.estimatedShort})`);
  if (layers.cables && hasCables) item("cables", <MarkGlyph kind="line" className={styles["cInfo"]} />, labels.layerNames.cables);

  const showStates = items.length > 0;
  const showIncidents = layers.incidents && counts.incidents > 0;
  const choropleth = layers.choropleth;
  if (!showStates && !showIncidents && !choropleth) return null;

  return (
    <div className={`${styles["panel"]} ${styles["legend"]}`} role="group" aria-label={labels.legend} data-globe-legend="">
      {showStates && (
        <div className={styles["legendSection"]}>
          <ul className={styles["legendList"]}>{items}</ul>
          {layers.nodes && counts.cells > 0 && <p className={styles["legendNote"]}>{labels.legendNodeSize}</p>}
          <ul className={styles["legendStates"]} style={{ marginTop: 6 }}>
            {(["operational", "degraded", "outage", "unknown"] as const).map((state) => (
              <li key={state} className={styles["legendItem"]}>
                <MarkGlyph
                  kind={state === "unknown" ? "ring" : "disc"}
                  className={styles[state === "operational" ? "cNode" : state === "degraded" ? "cWarn" : state === "outage" ? "cCrit" : "cUnknown"]}
                />
                <span>{labels.states[state]}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
      {showIncidents && (
        <div className={styles["legendSection"]}>
          <p className={styles["panelHeading"]}>{labels.layerNames.incidents}</p>
          <ul className={styles["legendStates"]}>
            {SEVERITIES.map((severity) => (
              <li key={severity} className={styles["legendItem"]}>
                <MarkGlyph kind="ring" className={styles[`cSev-${severity}`]} />
                <span>{labels.severities[severity]}</span>
              </li>
            ))}
          </ul>
          <p className={styles["legendNote"]}>{labels.legendIncident}</p>
        </div>
      )}
      {choropleth && (
        <div className={styles["legendSection"]} data-globe-choropleth={choropleth}>
          <p className={styles["panelHeading"]}>
            {labels.choroplethNames[choropleth]}
            {unitLabel(choropleth, labels) && <span className={styles["unit"]}> ({unitLabel(choropleth, labels)})</span>}
          </p>
          {choropleth === "health" ? (
            <ul className={styles["legendList"]}>
              {(["operational", "degraded", "outage"] as const).map((state) => (
                <li key={state} className={styles["legendItem"]}>
                  <MarkGlyph kind="square" className={styles[STATE_CLASS[state]]} />
                  <span>{labels.states[state]}</span>
                </li>
              ))}
            </ul>
          ) : (
            <>
              <div className={styles["ramp"]}>
                {SEQ_CLASSES.map((name) => (
                  <span key={name} className={`${styles["rampCell"]} ${styles[name]}`} />
                ))}
              </div>
              <div className={styles["rampScale"]} aria-hidden="true">
                {SEQ_CLASSES.map((name, index) => (
                  <span key={name}>{index < 5 ? format.number(CHOROPLETH_SCALES[choropleth].breaks[index]!, 1) : ""}</span>
                ))}
              </div>
              <p className={styles["srOnly"]}>
                {CHOROPLETH_SCALES[choropleth].breaks.map((bound) => format.number(bound, 1)).join(", ")} {unitLabel(choropleth, labels)}
              </p>
            </>
          )}
          <ul className={styles["legendList"]} style={{ marginTop: 6 }}>
            <li className={styles["legendItem"]}>
              <MarkGlyph kind="hatch" className={styles["cHatch"]} />
              <span>{labels.legendNoData}</span>
            </li>
          </ul>
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Text alternative
// ---------------------------------------------------------------------------

export interface SummaryProps {
  id: string;
  labels: GlobeLabels;
  layers: GlobeLayers;
  counts: SceneCounts;
  data: Partial<GlobeData> | undefined;
  format: Formatters;
  hrefForIncident(incidentId: string): string | null;
  Link: LinkComponent;
}

/**
 * What the map shows, as text: counts by layer and the open incidents as
 * links. Visually hidden, available to screen readers and to search.
 */
export function Summary({ id, labels, layers, counts, data, format, hrefForIncident, Link }: SummaryProps): ReactNode {
  const lines: string[] = [];
  const n = (value: number): string => format.number(value);
  if (layers.nodes) lines.push(fill(labels.summaryCells, { cells: n(counts.cells), nodes: n(counts.nodes), online: n(counts.nodesOnline) }));
  if (layers.anchors) lines.push(fill(labels.summaryAnchors, { n: n(counts.anchors) }));
  if (layers.facilities) lines.push(fill(labels.summaryFacilities, { n: n(counts.facilities) }));
  if (layers.targets) lines.push(fill(labels.summaryTargets, { n: n(counts.targets) }));
  if (layers.links) lines.push(fill(labels.summaryLinks, { n: n(counts.links) }));
  if (layers.bgp) lines.push(fill(labels.summaryRouting, { n: n(counts.bgp) }));
  if (counts.countries > 0) lines.push(fill(labels.summaryCountries, { n: n(counts.countries) }));
  if (layers.choropleth) lines.push(fill(labels.summaryShading, { name: labels.choroplethNames[layers.choropleth] }));
  const incidents = openIncidents(data?.incidents ?? []);

  return (
    <section id={id} className={styles["srOnly"]} aria-label={labels.summaryTitle} data-globe-summary="">
      <h2>{labels.summaryTitle}</h2>
      {data === undefined ? (
        <p>{labels.loading}</p>
      ) : (
        <>
          <ul>
            {lines.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
          <h3>{labels.openIncidents}</h3>
          {incidents.length === 0 ? (
            <p>{labels.noOpenIncidents}</p>
          ) : (
            <ul>
              {incidents.map((incident) => {
                const href = hrefForIncident(incident.id);
                const text = `${incident.public_id}: ${incident.title} (${labels.severities[incident.severity]}, ${labels.incidentStatus[incident.status]})`;
                return <li key={incident.id}>{href ? <Link href={href}>{text}</Link> : text}</li>;
              })}
            </ul>
          )}
        </>
      )}
    </section>
  );
}

// ---------------------------------------------------------------------------
// Tooltip and card content
// ---------------------------------------------------------------------------

export function EntityContent({ description, labels, compact }: { description: EntityDescription; labels: GlobeLabels; compact: boolean }): ReactNode {
  const rows = compact ? description.rows.slice(0, 3) : description.rows;
  return (
    <>
      {description.state && (
        <p className={styles["stateLine"]}>
          <StateGlyph state={description.state} />
          {labels.states[description.state]}
        </p>
      )}
      {description.severity && (
        <p className={styles["stateLine"]}>
          <MarkGlyph kind="triangleFilled" className={styles[`cSev-${description.severity}`]} />
          {labels.fieldSeverity}: {labels.severities[description.severity]}
        </p>
      )}
      {rows.length > 0 && (
        <dl className={styles["rows"]}>
          {rows.map((row) => (
            <div key={row.label} style={{ display: "contents" }}>
              <dt>{row.label}</dt>
              <dd data-missing={row.missing ? "true" : undefined}>{row.value}</dd>
            </div>
          ))}
        </dl>
      )}
      {description.note && <p className={styles["note"]}>{description.note}</p>}
    </>
  );
}

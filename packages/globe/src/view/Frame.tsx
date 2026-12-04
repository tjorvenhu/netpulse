"use client";

import { forwardRef, useCallback, useEffect, useId, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Globe as GlobeIcon, Map as MapIcon, Minus, Plus, RotateCcw, X, List } from "lucide-react";
import type { World } from "../core/countries";
import { resolveEntity, sameRef } from "../core/entities";
import { angularDistance } from "../core/geo";
import { arcHeight, buildScene } from "../core/scene";
import { readTheme } from "../core/theme";
import { resolveLabels } from "../labels";
import { DEFAULT_ASSET_BASE, DEFAULT_VIEW, defaultHrefFor, type GlobeProps, type HostProps, type LinkComponent } from "../props";
import { DEFAULT_LAYERS, TOGGLE_LAYER_KEYS, type CellActivity, type EntityRef, type GlobeEntity, type GlobeHandle, type GlobeLayers } from "../types";
import type { RendererAdapter, RendererFactory } from "./adapter";
import { createFormatters, describeEntity } from "./describe";
import styles from "./frame.module.css";
import { attachInput } from "./input";
import { EntityContent, LayerMenu, Legend, Readout, Summary, type ReadoutHandle } from "./parts";

export interface FrameProps extends GlobeProps, HostProps {
  kind: "3d" | "2d";
  createRenderer: RendererFactory;
}

const PlainLink: LinkComponent = ({ href, className, children }) => (
  <a href={href} className={className}>
    {children}
  </a>
);

function toMs(value: Date | number | string | null | undefined): number | null | undefined {
  if (value === undefined || value === null) return value;
  const ms = value instanceof Date ? value.getTime() : typeof value === "number" ? value : Date.parse(value);
  return Number.isFinite(ms) ? ms : null;
}

export function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(false);
  useEffect(() => {
    if (typeof matchMedia !== "function") return;
    const query = matchMedia("(prefers-reduced-motion: reduce)");
    const update = (): void => setReduced(query.matches);
    update();
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);
  return reduced;
}

export function mergeLayers(...parts: (Partial<GlobeLayers> | undefined)[]): GlobeLayers {
  const result = { ...DEFAULT_LAYERS };
  for (const part of parts) {
    if (!part) continue;
    for (const [key, value] of Object.entries(part)) {
      if (value !== undefined) (result as Record<string, unknown>)[key] = value;
    }
  }
  return result;
}

/** Height of the anchor point of an entity above the ground: arcs are anchored at their apex. */
function anchorHeight(entity: GlobeEntity): number {
  if (entity.type !== "link") return 0;
  const { from, to } = entity.link;
  return arcHeight(angularDistance(from.lat, from.lon, to.lat, to.lon));
}

/**
 * Everything around a renderer that is the same for the 3D globe and the 2D
 * map: sizing, visibility, input, layer state, selection, tooltips, readout,
 * controls, legend and the text alternative.
 */
export const Frame = forwardRef<GlobeHandle, FrameProps>(function Frame(props, ref) {
  const { kind, createRenderer, data, cables, onSwitchMode, notice, onFatal } = props;
  const rootRef = useRef<HTMLDivElement>(null);
  const stageRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const readoutRef = useRef<ReadoutHandle>(null);
  const tooltipRef = useRef<HTMLDivElement>(null);
  const cardRef = useRef<HTMLDivElement>(null);
  const rendererRef = useRef<RendererAdapter | null>(null);
  const [renderer, setRenderer] = useState<RendererAdapter | null>(null);
  const [world, setWorld] = useState<World | null>(null);
  const [drawn, setDrawn] = useState(false);
  const [hovered, setHovered] = useState<GlobeEntity | null>(null);
  const [legendOpen, setLegendOpen] = useState<boolean | null>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const [hintVisible, setHintVisible] = useState(false);
  const instructionsId = useId();
  const summaryId = useId();

  const labels = useMemo(() => resolveLabels(props.labels), [props.labels]);
  const locale = props.locale ?? "en";
  const format = useMemo(() => createFormatters(locale), [locale]);
  const reducedMotion = usePrefersReducedMotion();
  const Link = props.linkComponent ?? PlainLink;
  const hrefFor = props.hrefFor ?? defaultHrefFor;

  // Layers: controlled when the host passes `layers` and listens, otherwise local state.
  const [localLayers, setLocalLayers] = useState<GlobeLayers>(() => mergeLayers(props.defaultLayers, props.layers));
  const controlled = props.layers !== undefined && props.onLayersChange !== undefined;
  const layers = useMemo(() => (controlled ? mergeLayers(props.layers) : localLayers), [controlled, props.layers, localLayers]);
  const { onLayersChange } = props;
  const changeLayers = useCallback(
    (next: GlobeLayers) => {
      if (!controlled) setLocalLayers(next);
      onLayersChange?.(next);
    },
    [controlled, onLayersChange],
  );

  // Selection: controlled when `selected` is defined.
  const [localSelected, setLocalSelected] = useState<EntityRef | null>(null);
  const selectedRef = props.selected !== undefined ? props.selected : localSelected;
  const selectedKey = selectedRef ? `${selectedRef.type}:${selectedRef.id}` : null;

  const timeMs = toMs(props.time) ?? null;
  const dataTimeMs = toMs(props.dataTime);

  // The summary and the legend count the data itself, independent of zoom.
  const overview = useMemo(() => buildScene(data, layers, { clusterDeg: 0, timeMs: timeMs ?? Date.now(), cables }), [data, layers, cables, timeMs]);

  const selected = useMemo(
    () => resolveEntity(selectedRef, renderer?.scene ?? null, data, world, cables),
    // The key stands for the reference.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [selectedKey, renderer, data, world, cables],
  );

  // Latest values for callbacks that are registered once.
  const latest = useRef({ props, data, cables, selected, hovered, selectedRef });
  useLayoutEffect(() => {
    latest.current = { props, data, cables, selected, hovered, selectedRef };
  });
  const drawnRef = useRef(false);

  const sizes = useRef({ tooltip: [0, 0] as [number, number], card: [0, 0] as [number, number] });
  const screen = useRef([0, 0]);

  const place = useCallback((element: HTMLDivElement | null, entity: GlobeEntity | null, size: [number, number], offset: number): void => {
    if (!element) return;
    const view = rendererRef.current;
    const root = rootRef.current;
    if (!view || !root || !entity || entity.lat === null || entity.lon === null) {
      element.style.visibility = "hidden";
      return;
    }
    const out = screen.current;
    const visible = view.project(entity.lat, entity.lon, anchorHeight(entity), out);
    const width = root.clientWidth;
    const height = root.clientHeight;
    const ax = out[0]!;
    const ay = out[1]!;
    // Hidden on the far side of the globe and outside the view.
    if (!visible || ax < 0 || ay < 0 || ax > width || ay > height) {
      element.style.visibility = "hidden";
      return;
    }
    let x = ax + offset;
    if (x + size[0] > width - 8) x = ax - offset - size[0];
    let y = ay - size[1] - offset * 0.5;
    if (y < 8) y = ay + offset;
    x = Math.max(8, Math.min(width - size[0] - 8, x));
    y = Math.max(8, Math.min(height - size[1] - 8, y));
    element.style.transform = `translate3d(${Math.round(x)}px, ${Math.round(y)}px, 0)`;
    element.style.visibility = "visible";
  }, []);

  const placeOverlays = useCallback((): void => {
    const { selected: currentSelected, hovered: currentHovered } = latest.current;
    place(cardRef.current, currentSelected, sizes.current.card, 14);
    const showTooltip = currentHovered && !sameRef(currentHovered, currentSelected);
    place(tooltipRef.current, showTooltip ? currentHovered : null, sizes.current.tooltip, 12);
  }, [place]);

  const select = useCallback((entity: GlobeEntity | null): void => {
    const current = latest.current;
    const next = entity ? { type: entity.type, id: entity.id } : null;
    if (current.props.selected === undefined) setLocalSelected(next);
    if (!sameRef(next, current.selectedRef) || entity === null) current.props.onSelect?.(entity);
  }, []);

  // ------------------------------------------------------------------
  // Renderer lifecycle
  // ------------------------------------------------------------------

  const quality = props.quality ?? "auto";
  const assetBaseUrl = props.assetBaseUrl ?? DEFAULT_ASSET_BASE;
  const initialView = useRef(props.initialView ?? DEFAULT_VIEW);

  useEffect(() => {
    const root = rootRef.current;
    const stage = stageRef.current;
    const canvas = canvasRef.current;
    if (!root || !stage || !canvas) return;

    let view: RendererAdapter;
    try {
      view = createRenderer({
        canvas,
        assetBaseUrl,
        quality,
        theme: readTheme(root),
        initialView: initialView.current,
        callbacks: {
          onFrame(stats) {
            if (!drawnRef.current) {
              drawnRef.current = true;
              setDrawn(true);
            }
            placeOverlays();
            latest.current.props.onFrame?.({ ...stats, renderer: view.rendererName });
          },
          onView(next) {
            readoutRef.current?.setView(next.lat, next.lon);
          },
          onHover(hoverRef) {
            const current = latest.current;
            const entity = resolveEntity(hoverRef, view.scene, current.data, view.world, current.cables);
            stage.dataset["pointing"] = entity && entity.type !== "country" ? "true" : "false";
            setHovered(entity);
            current.props.onHover?.(entity);
          },
          onWorld(next) {
            setWorld(next);
          },
          onContextRestored() {
            placeOverlays();
          },
          onAssetError(error) {
            console.error("[netpulse-globe] asset could not be loaded", error);
          },
        },
      });
    } catch (error) {
      onFatal?.(error);
      return;
    }
    rendererRef.current = view;
    if (latest.current.props.debug) (root as HTMLDivElement & { __globe?: RendererAdapter }).__globe = view;
    setRenderer(view);
    setWorld(view.world);
    const start = view.getView();
    readoutRef.current?.setView(start.lat, start.lon);

    const detach = attachInput(stage, view, {
      onTap(x, y, pointerType) {
        const current = latest.current;
        const hit = view.pickAt(x, y, pointerType === "mouse" ? 3 : 12);
        const entity = resolveEntity(hit, view.scene, current.data, view.world, current.cables);
        if (!entity) {
          select(null);
          return;
        }
        if (entity.type === "cluster") {
          // A cluster opens up when approached.
          view.flyTo({ lat: entity.lat, lon: entity.lon, altitude: view.getView().altitude * 0.5 });
          return;
        }
        select(entity);
        if (entity.type !== "country" && entity.type !== "link" && entity.type !== "cable" && entity.lat !== null && entity.lon !== null) {
          view.flyTo({ lat: entity.lat, lon: entity.lon });
        }
      },
      onDoubleTap(x, y) {
        const ground = { lat: 0, lon: 0 };
        if (view.groundAt(x, y, ground)) view.flyTo({ ...ground, altitude: view.getView().altitude * 0.5 });
      },
      onEscape() {
        select(null);
      },
      onReset() {
        view.resetView();
      },
      onWheelIgnored() {
        setHintVisible(true);
      },
    });

    const resize = (): void => view.setSize(root.clientWidth, root.clientHeight, window.devicePixelRatio || 1);
    resize();
    const resizeObserver = new ResizeObserver(resize);
    resizeObserver.observe(root);
    window.addEventListener("resize", resize);

    // Nothing is rendered while the globe is off screen or the tab is hidden.
    let onScreen = true;
    const updateVisibility = (): void => view.setVisible(onScreen && document.visibilityState !== "hidden");
    const intersectionObserver =
      typeof IntersectionObserver === "function"
        ? new IntersectionObserver((entries) => {
            onScreen = entries[entries.length - 1]?.isIntersecting ?? true;
            updateVisibility();
          })
        : null;
    intersectionObserver?.observe(root);
    document.addEventListener("visibilitychange", updateVisibility);

    return () => {
      detach();
      resizeObserver.disconnect();
      intersectionObserver?.disconnect();
      window.removeEventListener("resize", resize);
      document.removeEventListener("visibilitychange", updateVisibility);
      rendererRef.current = null;
      setRenderer(null);
      view.dispose();
    };
  }, [createRenderer, assetBaseUrl, quality, onFatal, placeOverlays, select]);

  // ------------------------------------------------------------------
  // Props to renderer
  // ------------------------------------------------------------------

  useEffect(() => {
    renderer?.setData(data, layers, cables);
  }, [renderer, data, layers, cables]);

  useEffect(() => {
    renderer?.setTime(timeMs);
  }, [renderer, timeMs]);

  useEffect(() => {
    renderer?.setReducedMotion(reducedMotion);
  }, [renderer, reducedMotion]);

  useEffect(() => {
    renderer?.setAutoRotate(props.autoRotate ?? false);
  }, [renderer, props.autoRotate]);

  useEffect(() => {
    renderer?.setSelected(selectedRef ?? null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [renderer, selectedKey]);

  useEffect(() => {
    if (props.look) renderer?.setLook?.(props.look);
  }, [renderer, props.look]);

  const { activity } = props;
  useEffect(() => {
    if (!renderer || !activity || activity.length === 0) return;
    renderer.pulse(activity.map((item): CellActivity => (typeof item === "string" ? { cell_id: item } : item)));
  }, [renderer, activity]);

  // Tokens can change with the class or style of the container.
  useEffect(() => {
    if (renderer && rootRef.current) renderer.setTheme(readTheme(rootRef.current));
  }, [renderer, props.className, props.style]);

  useImperativeHandle(
    ref,
    () => ({
      flyTo(target, options) {
        rendererRef.current?.flyTo(target, options);
      },
      resetView() {
        rendererRef.current?.resetView();
      },
      zoomBy(factor) {
        rendererRef.current?.zoomBy(factor);
      },
      getView() {
        return rendererRef.current?.getView() ?? initialView.current;
      },
      refreshTheme() {
        if (rendererRef.current && rootRef.current) rendererRef.current.setTheme(readTheme(rootRef.current));
      },
    }),
    [],
  );

  // ------------------------------------------------------------------
  // Overlays
  // ------------------------------------------------------------------

  useLayoutEffect(() => {
    const tooltip = tooltipRef.current;
    const card = cardRef.current;
    sizes.current.tooltip = [tooltip?.offsetWidth ?? 0, tooltip?.offsetHeight ?? 0];
    sizes.current.card = [card?.offsetWidth ?? 0, card?.offsetHeight ?? 0];
    placeOverlays();
  });

  useEffect(() => {
    if (!hintVisible) return;
    const timer = setTimeout(() => setHintVisible(false), 1800);
    return () => clearTimeout(timer);
  }, [hintVisible]);

  // The legend starts open where there is room for it.
  useEffect(() => {
    if (legendOpen === null && rootRef.current) setLegendOpen(rootRef.current.clientWidth >= 720);
  }, [legendOpen]);

  const hoveredDescription = hovered && !sameRef(hovered, selected) ? describeEntity(hovered, labels, format, hrefFor) : null;
  const selectedDescription = selected ? describeEntity(selected, labels, format, hrefFor) : null;
  const status = data === undefined ? "loading" : overview.empty ? "empty" : "ok";
  const available = TOGGLE_LAYER_KEYS.filter((key) => (key === "cables" ? (cables?.length ?? 0) > 0 : key === "daynight" ? kind === "3d" : true));
  const incidentHref = (incidentId: string): string | null => {
    const incident = data?.incidents?.find((item) => item.id === incidentId);
    return incident ? hrefFor({ type: "incident", id: incident.id, lat: incident.lat, lon: incident.lon, incident }) : null;
  };

  let card: ReactNode = null;
  if (selectedDescription) {
    card = (
      <>
        <div className={styles["cardHead"]}>
          <div>
            <p className={styles["kind"]}>{selectedDescription.kind}</p>
            <p className={styles["title"]}>{selectedDescription.title}</p>
          </div>
          <button type="button" className={`${styles["button"]} ${styles["close"]}`} aria-label={labels.close} title={labels.close} onClick={() => select(null)}>
            <X aria-hidden="true" />
          </button>
        </div>
        <EntityContent description={selectedDescription} labels={labels} compact={false} />
        {selectedDescription.href && (
          <Link href={selectedDescription.href} className={styles["cardLink"]}>
            {labels.details}
          </Link>
        )}
      </>
    );
  }

  return (
    <div ref={rootRef} className={props.className ? `${styles["root"]} ${props.className}` : styles["root"]} style={props.style} data-globe-mode={kind} data-globe-ready={drawn ? "true" : "false"}>
      <div
        ref={stageRef}
        className={styles["stage"]}
        tabIndex={0}
        role="application"
        aria-label={kind === "3d" ? labels.globeLabel : labels.mapLabel}
        aria-describedby={`${instructionsId} ${summaryId}`}
        data-globe-stage=""
      >
        {!drawn && <div className={styles["placeholder"]} aria-hidden="true" />}
        <canvas ref={canvasRef} className={styles["canvas"]} role="img" aria-label={kind === "3d" ? labels.globeLabel : labels.mapLabel} />
      </div>
      <p id={instructionsId} className={styles["srOnly"]}>
        {kind === "3d" ? labels.instructions3d : labels.instructions2d}
      </p>
      <Summary id={summaryId} labels={labels} layers={layers} counts={overview.counts} data={data} format={format} hrefForIncident={incidentHref} Link={Link} />

      {notice && <p className={styles["notice"]}>{notice}</p>}
      <div className={styles["hint"]} data-visible={hintVisible ? "true" : "false"} aria-hidden="true">
        {labels.scrollHint}
      </div>

      <Readout ref={readoutRef} labels={labels} timeMs={timeMs} dataTimeMs={dataTimeMs} status={status} demo={props.demo ?? false} />

      <div className={styles["dock"]}>
        {legendOpen && !menuOpen && <Legend labels={labels} layers={layers} counts={overview.counts} format={format} hasCables={(cables?.length ?? 0) > 0} />}
        <div className={styles["controls"]}>
          <div className={styles["group"]}>
            <button type="button" className={styles["button"]} aria-label={labels.legend} title={labels.legend} aria-pressed={legendOpen ?? false} onClick={() => setLegendOpen((value) => !value)}>
              <List aria-hidden="true" />
            </button>
            <LayerMenu labels={labels} layers={layers} onChange={changeLayers} available={available} onOpenChange={setMenuOpen} />
            {onSwitchMode && (
              <button
                type="button"
                className={styles["button"]}
                aria-label={kind === "3d" ? labels.switchTo2d : labels.switchTo3d}
                title={kind === "3d" ? labels.switchTo2d : labels.switchTo3d}
                onClick={onSwitchMode}
                data-globe-switch=""
              >
                {kind === "3d" ? <MapIcon aria-hidden="true" /> : <GlobeIcon aria-hidden="true" />}
              </button>
            )}
          </div>
          <div className={styles["group"]}>
            <button type="button" className={styles["button"]} aria-label={labels.resetView} title={labels.resetView} onClick={() => rendererRef.current?.resetView()}>
              <RotateCcw aria-hidden="true" />
            </button>
            <button type="button" className={styles["button"]} aria-label={labels.zoomOut} title={labels.zoomOut} onClick={() => rendererRef.current?.zoomBy(1 / 0.62)}>
              <Minus aria-hidden="true" />
            </button>
            <button type="button" className={styles["button"]} aria-label={labels.zoomIn} title={labels.zoomIn} onClick={() => rendererRef.current?.zoomBy(0.62)}>
              <Plus aria-hidden="true" />
            </button>
          </div>
        </div>
      </div>

      <div ref={tooltipRef} className={`${styles["float"]} ${styles["tooltip"]}`} role="tooltip" data-globe-tooltip="">
        {hoveredDescription && (
          <>
            <p className={styles["kind"]}>{hoveredDescription.kind}</p>
            <p className={styles["title"]}>{hoveredDescription.title}</p>
            <EntityContent description={hoveredDescription} labels={labels} compact />
          </>
        )}
      </div>
      <div ref={cardRef} className={`${styles["float"]} ${styles["panel"]} ${styles["card"]}`} role="group" aria-live="polite" aria-label={selectedDescription?.kind} data-globe-card="">
        {card}
      </div>
    </div>
  );
});

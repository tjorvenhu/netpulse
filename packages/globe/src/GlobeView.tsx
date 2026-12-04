"use client";

import { Component, forwardRef, lazy, Suspense, useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, type ReactNode } from "react";
import { resolveLabels } from "./labels";
import { DEFAULT_VIEW, type GlobeViewProps } from "./props";
import type { EntityRef, GlobeEntity, GlobeHandle, GlobeLayers, GlobeViewState } from "./types";
import { mergeLayers, usePrefersReducedMotion } from "./view/Frame";
import styles from "./view/frame.module.css";

// The renderers are separate chunks: three.js for the globe, d3-geo for the
// map. Neither is part of the page's initial JavaScript.
const LazyGlobe = lazy(() => import("./Globe"));
const LazyMap2D = lazy(() => import("./Map2D"));

let webgl2Support: boolean | null = null;

/** Whether this browser gives out a WebGL2 context. Checked once. */
export function hasWebGL2(): boolean {
  if (webgl2Support !== null) return webgl2Support;
  try {
    const canvas = document.createElement("canvas");
    const gl = canvas.getContext("webgl2");
    webgl2Support = gl !== null;
    gl?.getExtension("WEBGL_lose_context")?.loseContext();
  } catch {
    webgl2Support = false;
  }
  return webgl2Support;
}

class RendererBoundary extends Component<{ onError(error: unknown): void; children: ReactNode }, { failed: boolean }> {
  override state = { failed: false };

  static getDerivedStateFromError(): { failed: boolean } {
    return { failed: true };
  }

  override componentDidCatch(error: unknown): void {
    this.props.onError(error);
  }

  override render(): ReactNode {
    return this.state.failed ? null : this.props.children;
  }
}

function Shell({ className, style }: Pick<GlobeViewProps, "className" | "style">): ReactNode {
  return (
    <div className={className ? `${styles["root"]} ${className}` : styles["root"]} style={style} data-globe-mode="pending">
      <div className={styles["placeholder"]} aria-hidden="true" />
    </div>
  );
}

/**
 * The globe as the host app mounts it. Picks the 3D globe when WebGL2 is
 * available and the 2D map otherwise, lets the visitor switch, loads the
 * heavy parts lazily and never lets a renderer failure reach the page.
 */
export const GlobeView = forwardRef<GlobeHandle, GlobeViewProps>(function GlobeView(props, ref) {
  const { mode = "auto", onModeChange, staticWhenReducedMotion = false, storageKey = "netpulse:globe:mode", ...rest } = props;
  const reducedMotion = usePrefersReducedMotion();
  const [webgl, setWebgl] = useState<boolean | null>(null);
  const [choice, setChoice] = useState<"3d" | "2d" | null>(null);
  const [failed, setFailed] = useState(false);
  const inner = useRef<GlobeHandle>(null);
  const view = useRef<GlobeViewState>(rest.initialView ?? DEFAULT_VIEW);
  const labels = useMemo(() => resolveLabels(rest.labels), [rest.labels]);

  useEffect(() => {
    setWebgl(hasWebGL2());
    if (!storageKey) return;
    try {
      const stored = localStorage.getItem(storageKey);
      if (stored === "3d" || stored === "2d") setChoice(stored);
    } catch {
      // Storage can be blocked; the choice then lasts for the visit.
    }
  }, [storageKey]);

  // Layers and selection live here so that they survive a switch between 3D and 2D.
  const [localLayers, setLocalLayers] = useState<GlobeLayers>(() => mergeLayers(rest.defaultLayers, rest.layers));
  const layersControlled = rest.layers !== undefined && rest.onLayersChange !== undefined;
  const layers = useMemo(() => (layersControlled ? mergeLayers(rest.layers) : localLayers), [layersControlled, rest.layers, localLayers]);
  const { onLayersChange, onSelect } = rest;
  const changeLayers = useCallback(
    (next: GlobeLayers) => {
      setLocalLayers(next);
      onLayersChange?.(next);
    },
    [onLayersChange],
  );
  const [localSelected, setLocalSelected] = useState<EntityRef | null>(null);
  const selected = rest.selected !== undefined ? rest.selected : localSelected;
  const select = useCallback(
    (entity: GlobeEntity | null) => {
      setLocalSelected(entity ? { type: entity.type, id: entity.id } : null);
      onSelect?.(entity);
    },
    [onSelect],
  );

  let resolved: "3d" | "2d" | null = null;
  if (webgl !== null) {
    if (failed || !webgl) resolved = "2d";
    else if (mode !== "auto") resolved = choice ?? mode;
    else resolved = choice ?? (staticWhenReducedMotion && reducedMotion ? "2d" : "3d");
  }

  const canSwitch = webgl === true && !failed;
  const switchMode = useCallback(() => {
    const next = resolved === "3d" ? "2d" : "3d";
    // Carry the view over to the other renderer.
    view.current = inner.current?.getView() ?? view.current;
    setChoice(next);
    onModeChange?.(next);
    if (storageKey) {
      try {
        localStorage.setItem(storageKey, next);
      } catch {
        // See above.
      }
    }
  }, [resolved, onModeChange, storageKey]);

  const fail = useCallback((error: unknown) => {
    console.error("[netpulse-globe] 3D renderer failed, showing the 2D map", error);
    setFailed(true);
  }, []);

  useImperativeHandle(
    ref,
    () => ({
      flyTo: (target, options) => inner.current?.flyTo(target, options),
      resetView: () => inner.current?.resetView(),
      zoomBy: (factor) => inner.current?.zoomBy(factor),
      getView: () => inner.current?.getView() ?? view.current,
      refreshTheme: () => inner.current?.refreshTheme(),
    }),
    [],
  );

  if (resolved === null) return <Shell className={rest.className} style={rest.style} />;

  const shared = {
    ...rest,
    layers,
    onLayersChange: changeLayers,
    selected,
    onSelect: select,
    initialView: view.current,
    onSwitchMode: canSwitch ? switchMode : undefined,
  };
  const fellBack = resolved === "2d" && (failed || !webgl) && mode !== "2d";

  return (
    <RendererBoundary key={resolved} onError={fail}>
      <Suspense fallback={<Shell className={rest.className} style={rest.style} />}>
        {resolved === "3d" ? <LazyGlobe ref={inner} {...shared} onFatal={fail} /> : <LazyMap2D ref={inner} {...shared} notice={fellBack ? labels.fallbackNote : undefined} />}
      </Suspense>
    </RendererBoundary>
  );
});

export default GlobeView;

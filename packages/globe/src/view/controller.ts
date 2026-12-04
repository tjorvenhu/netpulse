import type { LatLon } from "../core/geo";
import type { EntityRef, GlobeViewState } from "../types";

/**
 * What the input handling and the DOM overlays need from a renderer. The 3D
 * engine and the 2D map both implement it.
 */
export interface ViewController {
  dragStart(nowMs: number): void;
  /** Pointer movement in CSS pixels since the last call. */
  dragBy(dx: number, dy: number, dtSec: number, nowMs: number): void;
  dragEnd(nowMs: number, idleMs: number): void;
  /** Factors below 1 zoom in. */
  zoomBy(factor: number): void;
  /** Keyboard step: -1, 0 or 1 per axis. */
  nudge(stepX: number, stepY: number): void;
  /** Reports the pointer position for hover, null when it left. */
  pointerAt(x: number | null, y: number, tolerance: number): void;
  pickAt(x: number, y: number, tolerance: number): EntityRef | null;
  groundAt(x: number, y: number, out: LatLon): boolean;
  flyTo(target: Partial<GlobeViewState> & LatLon, options?: { duration?: number }): void;
  resetView(): void;
  getView(): GlobeViewState;
  /** Screen position of a ground point lifted by `height` earth radii. False when hidden. */
  project(lat: number, lon: number, height: number, out: number[]): boolean;
}

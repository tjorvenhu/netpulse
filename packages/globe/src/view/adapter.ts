import type { World } from "../core/countries";
import type { Scene } from "../core/scene";
import type { GlobeTheme } from "../core/theme";
import type { CellActivity, EntityRef, GlobeCable, GlobeData, GlobeLayers, GlobeQuality, GlobeViewState } from "../types";
import type { ViewController } from "./controller";

export interface RendererStats {
  frames: number;
  cpuMs: number;
  calls: number;
  triangles: number;
  at: number;
}

export interface RendererCallbacks {
  onFrame?(stats: RendererStats): void;
  onView?(view: GlobeViewState): void;
  onHover?(ref: EntityRef | null): void;
  onReady?(): void;
  onWorld?(world: World): void;
  onContextLost?(): void;
  onContextRestored?(): void;
  onAssetError?(error: unknown): void;
}

export interface RendererInit {
  canvas: HTMLCanvasElement;
  assetBaseUrl: string;
  quality: GlobeQuality;
  theme: GlobeTheme;
  initialView: GlobeViewState;
  callbacks: RendererCallbacks;
}

/** A renderer as the shared frame component drives it. Implemented by the 3D engine and the 2D map. */
export interface RendererAdapter extends ViewController {
  readonly world: World | null;
  readonly scene: Scene;
  readonly stats: RendererStats;
  /** Human readable description of what draws (GPU name or "Canvas 2D"). */
  readonly rendererName: string;
  continuous: boolean;
  setSize(width: number, height: number, devicePixelRatio: number): void;
  setTheme(theme: GlobeTheme): void;
  setData(data: Partial<GlobeData> | undefined, layers: GlobeLayers, cables: readonly GlobeCable[] | undefined): void;
  setTime(timeMs: number | null): void;
  setSelected(ref: EntityRef | null): void;
  setAutoRotate(enabled: boolean): void;
  setReducedMotion(reduced: boolean): void;
  setVisible(visible: boolean): void;
  pulse(events: readonly CellActivity[]): void;
  setLook?(look: Record<string, number>): void;
  dispose(): void;
}

export type RendererFactory = (init: RendererInit) => RendererAdapter;

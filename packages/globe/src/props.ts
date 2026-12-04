import type { ComponentType, CSSProperties, ReactNode } from "react";
import type { DeepPartial, GlobeLabels } from "./labels";
import type {
  CellActivity,
  EntityRef,
  GlobeCable,
  GlobeData,
  GlobeEntity,
  GlobeLayers,
  GlobeMode,
  GlobeQuality,
  GlobeViewState,
} from "./types";

/** Link component of the host app (e.g. next/link). Defaults to a plain anchor. */
export type LinkComponent = ComponentType<{ href: string; className?: string | undefined; children?: ReactNode }>;

export interface GlobeProps {
  /** Data of GET /api/v1/globe, or a part of it. `undefined` means "still loading". */
  data?: Partial<GlobeData> | undefined;
  /** Layer switches. Controlled when given together with `onLayersChange`; missing keys take the defaults. */
  layers?: Partial<GlobeLayers> | undefined;
  /** Initial layer switches when uncontrolled. */
  defaultLayers?: Partial<GlobeLayers> | undefined;
  onLayersChange?: ((layers: GlobeLayers) => void) | undefined;
  /**
   * Cells that just received results (stream event "cell_activity"). Every
   * new array lets those cells pulse once. Ignored under reduced motion.
   */
  activity?: readonly (string | CellActivity)[] | undefined;
  /** Moment shown: sun position and readout. Defaults to now and then follows the clock. */
  time?: Date | number | string | undefined;
  /** Timestamp of the newest measurement (Meta.freshness.newest_data_at) for the "data age" readout. */
  dataTime?: Date | number | string | null | undefined;
  /** Submarine cables. The package ships none. */
  cables?: readonly GlobeCable[] | undefined;
  /** Selected entity. Controlled when defined (pass null for "none"). */
  selected?: EntityRef | null | undefined;
  onSelect?: ((entity: GlobeEntity | null) => void) | undefined;
  onHover?: ((entity: GlobeEntity | null) => void) | undefined;
  initialView?: GlobeViewState | undefined;
  /** Slow idle rotation. Pauses on interaction, off under reduced motion and while hidden. */
  autoRotate?: boolean | undefined;
  quality?: GlobeQuality | undefined;
  labels?: DeepPartial<GlobeLabels> | undefined;
  /** BCP 47 locale for numbers and country names. */
  locale?: string | undefined;
  linkComponent?: LinkComponent | undefined;
  /** Detail page of an entity. Defaults to `href` of points and `/incidents/<public_id>` for incidents. */
  hrefFor?: ((entity: GlobeEntity) => string | null) | undefined;
  /** Shows a "demo data" tag in the readout. */
  demo?: boolean | undefined;
  /** Where the files of `@netpulse/globe/assets` are served. Default "/globe". */
  assetBaseUrl?: string | undefined;
  className?: string | undefined;
  style?: CSSProperties | undefined;
  /** Tuning of the earth shader, for the development harness. */
  look?: Record<string, number> | undefined;
  /**
   * Exposes the renderer as `__globe` on the root element, for the harness,
   * end-to-end tests and measurements. Off in production.
   */
  debug?: boolean | undefined;
  /** Called after every rendered frame, for performance panels. */
  onFrame?: ((stats: { frames: number; cpuMs: number; calls: number; triangles: number; at: number; renderer: string }) => void) | undefined;
}

export interface GlobeViewProps extends GlobeProps {
  /** "auto" picks 3D when WebGL2 works and 2D otherwise. The user can switch. */
  mode?: GlobeMode | undefined;
  onModeChange?: ((mode: "3d" | "2d") => void) | undefined;
  /**
   * With "auto": visitors who prefer reduced motion get the static 2D map
   * unless they switch to 3D themselves.
   */
  staticWhenReducedMotion?: boolean | undefined;
  /** localStorage key that remembers the visitor's 2D/3D choice. null disables it. */
  storageKey?: string | null | undefined;
}

export const DEFAULT_VIEW: GlobeViewState = { lat: 28, lon: 12, altitude: 2.4 };
export const DEFAULT_ASSET_BASE = "/globe";

export function defaultHrefFor(entity: GlobeEntity): string | null {
  if (entity.type === "point") return entity.point.href;
  if (entity.type === "incident") return `/incidents/${encodeURIComponent(entity.incident.public_id)}`;
  return null;
}

/** Internal: what GlobeView adds when it hosts a renderer. */
export interface HostProps {
  /** Renders the 2D/3D switch when set. */
  onSwitchMode?: (() => void) | undefined;
  /** A quiet line at the top, e.g. why the 2D map is shown. */
  notice?: string | undefined;
  /** The renderer could not start or broke. */
  onFatal?: ((error: unknown) => void) | undefined;
}

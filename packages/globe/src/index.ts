/**
 * @netpulse/globe
 *
 * Import `GlobeView` from here. It loads the 3D globe (`@netpulse/globe/globe`)
 * or the 2D map (`@netpulse/globe/map2d`) on demand, so this entry point
 * stays small. Usage and API: docs/design/globe.md.
 */
export { GlobeView, hasWebGL2 } from "./GlobeView";
export { DEFAULT_LABELS, resolveLabels, type DeepPartial, type GlobeLabels } from "./labels";
export { DEFAULT_ASSET_BASE, DEFAULT_VIEW, defaultHrefFor, type GlobeProps, type GlobeViewProps, type LinkComponent } from "./props";
export {
  CHOROPLETH_KEYS,
  DEFAULT_LAYERS,
  TOGGLE_LAYER_KEYS,
  type CellActivity,
  type ChoroplethKey,
  type ClusterInfo,
  type CountryInfo,
  type CountryState,
  type EntityRef,
  type EntityType,
  type GlobeBgpEvent,
  type GlobeCable,
  type GlobeData,
  type GlobeEntity,
  type GlobeHandle,
  type GlobeIncident,
  type GlobeLayers,
  type GlobeLink,
  type GlobeLinkEnd,
  type GlobeMode,
  type GlobePoint,
  type GlobePointKind,
  type GlobeQuality,
  type GlobeViewState,
  type IncidentStatus,
  type NetworkType,
  type ObservedState,
  type ProbeCell,
  type Severity,
  type ToggleLayerKey,
} from "./types";

import { geoCircle, geoGraticule, geoNaturalEarth1, geoPath, type GeoPermissibleObjects, type GeoProjection } from "d3-geo";
import { clusterGridForAltitude } from "../core/cluster";
import { CountryIndex, type World } from "../core/countries";
import { countryIndexOf } from "../core/entities";
import { EARTH_RADIUS_KM, RAD, clamp, vec3ToLatLon, type LatLon } from "../core/geo";
import { pickScene, type Projector } from "../core/picking";
import { countryFill, fillColor } from "../core/scales";
import { buildScene, entityKey, markColor, SHAPE, type Scene, type SceneMark } from "../core/scene";
import { subsolarPoint } from "../core/sun";
import { mixColor, stateColor, toCss, type GlobeTheme, type Rgba } from "../core/theme";
import { assetUrl, loadWorld } from "../core/loadWorld";
import { DEFAULT_LAYERS, type CellActivity, type EntityRef, type GlobeCable, type GlobeData, type GlobeLayers, type GlobeViewState, type ObservedState } from "../types";
import type { RendererAdapter, RendererCallbacks, RendererInit, RendererStats } from "../view/adapter";

const MAX_ZOOM = 40;
const REFERENCE_ALTITUDE = 2.4;
const PULSE_MS = 1600;
const AMBIENT_FRAME_MS = 33;

interface ArcGroup {
  state: ObservedState;
  estimate: boolean;
  path: Path2D;
}

interface Pulse {
  x: number;
  y: number;
  radius: number;
  color: Rgba;
  start: number;
}

/**
 * The 2D map: a Natural Earth projection drawn with Canvas 2D, in the visual
 * language of the globe and with the same data, layers and picking.
 *
 * Geometry is projected once into Path2D objects. Panning and zooming only
 * change the canvas transform, so a frame costs a few fills and strokes.
 */
export class Map2DRenderer implements RendererAdapter, Projector {
  readonly rendererName = "Canvas 2D";
  readonly stats: RendererStats = { frames: 0, cpuMs: 0, calls: 0, triangles: 0, at: 0 };
  continuous = false;
  world: World | null = null;
  scene: Scene;

  private readonly canvas: HTMLCanvasElement;
  private readonly ctx: CanvasRenderingContext2D;
  private readonly callbacks: RendererCallbacks;
  private readonly abort = new AbortController();
  private readonly projection: GeoProjection = geoNaturalEarth1();
  private readonly initialView: GlobeViewState;
  private theme: GlobeTheme;
  private data: Partial<GlobeData> | undefined;
  private layers: GlobeLayers = DEFAULT_LAYERS;
  private cables: readonly GlobeCable[] | undefined;
  private countryIndex: CountryIndex | null = null;

  private width = 1;
  private height = 1;
  private pixelRatio = 1;
  /** Zoom factor and offset of the projected map on the canvas, in CSS pixels. */
  private zoom = 1;
  private targetZoom = 1;
  /**
   * Zoom that corresponds to the reference altitude. 1 where the whole map
   * fills the view; larger in a portrait view, where the whole map would be
   * a thin band.
   */
  private baseZoom = 1;
  /** Width of the whole map in CSS pixels at zoom 1. */
  private mapWidth = 1;
  private offsetX = 0;
  private offsetY = 0;
  private clusterDeg = 0;
  private drawnArcLimit = Infinity;

  private spherePath = new Path2D();
  private graticulePath = new Path2D();
  private landPath = new Path2D();
  private borderPath = new Path2D();
  private coastPath = new Path2D();
  private countryPaths: Path2D[] = [];
  private nightPaths: Path2D[] = [];
  private ringPaths: Path2D[] = [];
  private arcGroups: ArcGroup[] = [];
  private cablePath = new Path2D();
  /** Projected position of every mark before zoom and offset. */
  private markXY = new Float32Array(0);
  private hatch: CanvasPattern | null = null;

  private hovered: EntityRef | null = null;
  private selected: EntityRef | null = null;
  private pulses: Pulse[] = [];
  private pendingPointer: { x: number; y: number; tolerance: number } | null = null;
  private pointerInside = false;
  private fixedTimeMs: number | null = null;
  private reducedMotion = false;
  private visible = true;
  private disposed = false;
  private rafId = 0;
  private needsRender = true;
  private lastTickMs = 0;
  private lastRenderMs = -Infinity;
  private dataOpacity = 0;
  private sunTimer: ReturnType<typeof setInterval> | undefined;
  private readonly scratch: LatLon = { lat: 0, lon: 0 };

  constructor(init: RendererInit) {
    this.canvas = init.canvas;
    const ctx = init.canvas.getContext("2d");
    if (!ctx) throw new Error("Canvas 2D is not available");
    this.ctx = ctx;
    this.callbacks = init.callbacks;
    this.theme = init.theme;
    this.initialView = init.initialView;
    this.clusterDeg = clusterGridForAltitude(this.altitude());
    this.scene = buildScene(undefined, this.layers, { clusterDeg: this.clusterDeg, timeMs: Date.now() });
    this.setTime(null);

    const detailed = init.quality !== "low" && !(typeof matchMedia === "function" && matchMedia("(pointer: coarse)").matches);
    const load = async (): Promise<void> => {
      try {
        this.setWorld(await loadWorld(assetUrl(init.assetBaseUrl, "countries-110m.json"), this.abort.signal));
        this.callbacks.onReady?.();
        if (detailed) this.setWorld(await loadWorld(assetUrl(init.assetBaseUrl, "countries-50m.json"), this.abort.signal));
      } catch (error) {
        if (!this.abort.signal.aborted) this.callbacks.onAssetError?.(error);
      }
    };
    void load();
    this.invalidate();
  }

  // -------------------------------------------------------------------------
  // Adapter
  // -------------------------------------------------------------------------

  setSize(width: number, height: number, devicePixelRatio: number): void {
    const ratio = clamp(devicePixelRatio, 1, 2);
    if (width === this.width && height === this.height && ratio === this.pixelRatio) return;
    const first = this.width === 1 && this.height === 1;
    const centre = first ? this.initialView : this.getView();
    this.width = Math.max(1, width);
    this.height = Math.max(1, height);
    this.pixelRatio = ratio;
    this.canvas.width = Math.round(this.width * ratio);
    this.canvas.height = Math.round(this.height * ratio);
    const pad = Math.min(24, this.width * 0.04);
    this.projection.fitExtent(
      [
        [pad, pad],
        [this.width - pad, this.height - pad],
      ],
      { type: "Sphere" },
    );
    const bounds = geoPath(this.projection).bounds({ type: "Sphere" });
    this.mapWidth = Math.max(1, bounds[1][0] - bounds[0][0]);
    const mapHeight = Math.max(1, bounds[1][1] - bounds[0][1]);
    this.baseZoom = clamp((0.42 * this.height) / mapHeight, 1, 2.4);
    if (first) this.zoom = this.targetZoom = this.zoomForAltitude(this.initialView.altitude);
    this.clusterDeg = clusterGridForAltitude(this.altitude());
    this.rebuildStatic();
    this.rebuildScene();
    this.centreOn(centre.lat, centre.lon);
    this.emitView();
    this.invalidate();
  }

  setTheme(theme: GlobeTheme): void {
    this.theme = theme;
    this.hatch = null;
    this.invalidate();
  }

  setData(data: Partial<GlobeData> | undefined, layers: GlobeLayers, cables: readonly GlobeCable[] | undefined): void {
    this.data = data;
    this.layers = layers;
    this.cables = cables;
    this.rebuildScene();
  }

  setTime(timeMs: number | null): void {
    this.fixedTimeMs = timeMs;
    if (this.sunTimer !== undefined) clearInterval(this.sunTimer);
    this.sunTimer = undefined;
    if (timeMs === null) {
      this.sunTimer = setInterval(() => {
        this.rebuildNight();
        this.invalidate();
      }, 60_000);
    }
    this.rebuildNight();
    this.invalidate();
  }

  setSelected(ref: EntityRef | null): void {
    this.selected = ref;
    this.invalidate();
  }

  setAutoRotate(): void {
    // A flat map does not rotate.
  }

  setReducedMotion(reduced: boolean): void {
    this.reducedMotion = reduced;
    if (reduced) {
      this.zoom = this.targetZoom;
      this.pulses = [];
    }
    this.invalidate();
  }

  setVisible(visible: boolean): void {
    if (visible === this.visible) return;
    this.visible = visible;
    if (visible) {
      this.lastTickMs = 0;
      this.invalidate();
    } else if (this.rafId !== 0) {
      cancelAnimationFrame(this.rafId);
      this.rafId = 0;
    }
  }

  pulse(events: readonly CellActivity[]): void {
    if (this.reducedMotion || !this.visible || !this.layers.nodes) return;
    const now = performance.now();
    const index = new Map(this.scene.marks.map((mark, i) => [mark.key, i]));
    let added = 0;
    for (const event of events) {
      if (added >= 24 || this.pulses.length >= 200) break;
      const key = this.scene.cellOwner.get(event.cell_id) ?? `cell:${event.cell_id}`;
      const i = index.get(key);
      if (i === undefined) continue;
      const mark = this.scene.marks[i]!;
      this.pulses.push({ x: this.markXY[i * 2]!, y: this.markXY[i * 2 + 1]!, radius: mark.radius, color: markColor(this.theme, mark), start: now });
      added++;
    }
    if (added > 0) this.invalidate();
  }

  dispose(): void {
    this.disposed = true;
    this.abort.abort();
    if (this.rafId !== 0) cancelAnimationFrame(this.rafId);
    if (this.sunTimer !== undefined) clearInterval(this.sunTimer);
  }

  // -------------------------------------------------------------------------
  // ViewController
  // -------------------------------------------------------------------------

  dragStart(): void {
    // Nothing to prepare: the map follows the pointer directly.
  }

  dragBy(dx: number, dy: number): void {
    this.offsetX += dx;
    this.offsetY += dy;
    this.clampOffset();
    this.emitView();
    this.invalidate();
  }

  dragEnd(): void {
    // No inertia on the map.
  }

  zoomBy(factor: number): void {
    this.targetZoom = clamp(this.targetZoom / factor, 1, MAX_ZOOM);
    if (this.reducedMotion) this.applyZoom(this.targetZoom);
    this.invalidate();
  }

  nudge(stepX: number, stepY: number): void {
    const step = Math.min(this.width, this.height) * 0.12;
    this.dragBy(-stepX * step, stepY * step);
  }

  pointerAt(x: number | null, y: number, tolerance: number): void {
    if (x === null) {
      this.pointerInside = false;
      this.pendingPointer = null;
      this.setHovered(null);
      return;
    }
    this.pointerInside = true;
    this.pendingPointer = { x, y, tolerance };
    this.invalidate(false);
  }

  pickAt(x: number, y: number, tolerance: number): EntityRef | null {
    return pickScene(this.scene, this, x, y, { tolerance, arcLimit: this.arcLimit(), countries: this.countryIndex });
  }

  groundAt(x: number, y: number, out: LatLon): boolean {
    return this.unproject(x, y, out);
  }

  flyTo(target: Partial<GlobeViewState> & LatLon): void {
    if (target.altitude !== undefined) {
      this.targetZoom = this.zoomForAltitude(target.altitude);
      this.applyZoom(this.targetZoom);
    }
    this.centreOn(target.lat, target.lon);
    this.emitView();
    this.invalidate();
  }

  resetView(): void {
    this.flyTo(this.initialView);
  }

  getView(): GlobeViewState {
    const centre = this.scratch;
    if (!this.unprojectRaw(this.width / 2, this.height / 2, centre)) {
      centre.lat = 0;
      centre.lon = 0;
    }
    return { lat: clamp(centre.lat, -90, 90), lon: clamp(centre.lon, -180, 180), altitude: this.altitude() };
  }

  project(lat: number, lon: number, height: number, out: number[]): boolean;
  project(x: number, y: number, z: number, height: number, out: number[]): boolean;
  project(a: number, b: number, c: number, d: number | number[], e?: number[]): boolean {
    let lat = a;
    let lon = b;
    let out: number[];
    if (Array.isArray(d)) {
      out = d;
    } else {
      vec3ToLatLon(a, b, c, this.scratch);
      lat = this.scratch.lat;
      lon = this.scratch.lon;
      out = e!;
    }
    const point = this.projection([lon, lat]);
    if (!point) return false;
    out[0] = point[0] * this.zoom + this.offsetX;
    out[1] = point[1] * this.zoom + this.offsetY;
    return true;
  }

  unproject(sx: number, sy: number, out: LatLon): boolean {
    const ctx = this.ctx;
    ctx.save();
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    const inside = ctx.isPointInPath(this.spherePath, (sx - this.offsetX) / this.zoom, (sy - this.offsetY) / this.zoom);
    ctx.restore();
    return inside && this.unprojectRaw(sx, sy, out);
  }

  markScale(): number {
    // Marks follow the scale of the map, damped: 9 px per degree is what the
    // globe shows at its reference altitude on a desktop screen.
    const pxPerDegree = (this.mapWidth / 360) * this.zoom;
    return clamp(Math.sqrt(pxPerDegree / 9), 0.3, 2.1);
  }

  /** A line that jumps further than this between two samples crosses the edge of the map. */
  get segmentLimit(): number {
    return this.width * this.zoom * 0.4;
  }

  // -------------------------------------------------------------------------
  // View
  // -------------------------------------------------------------------------

  /** Zoomed out only the most relevant links are drawn, as on the globe. */
  private arcLimit(): number {
    return this.altitude() > 1.5 ? 120 : Infinity;
  }

  private altitude(): number {
    return (REFERENCE_ALTITUDE * this.baseZoom) / this.zoom;
  }

  private zoomForAltitude(altitude: number): number {
    return clamp((REFERENCE_ALTITUDE * this.baseZoom) / altitude, 1, MAX_ZOOM);
  }

  private unprojectRaw(sx: number, sy: number, out: LatLon): boolean {
    const point = this.projection.invert?.([(sx - this.offsetX) / this.zoom, (sy - this.offsetY) / this.zoom]);
    if (!point || !Number.isFinite(point[0]) || !Number.isFinite(point[1])) return false;
    out.lon = point[0];
    out.lat = point[1];
    return true;
  }

  private centreOn(lat: number, lon: number): void {
    const point = this.projection([lon, lat]);
    if (!point) return;
    this.offsetX = this.width / 2 - point[0] * this.zoom;
    this.offsetY = this.height / 2 - point[1] * this.zoom;
    this.clampOffset();
  }

  /** Keeps the map from leaving the view: at zoom 1 it is fixed, further in it can move to its edges. */
  private clampOffset(): void {
    const minX = this.width - this.width * this.zoom;
    const minY = this.height - this.height * this.zoom;
    this.offsetX = clamp(this.offsetX, minX, 0);
    this.offsetY = clamp(this.offsetY, minY, 0);
  }

  /** Changes the zoom around the centre of the view. */
  private applyZoom(next: number): void {
    const cx = this.width / 2;
    const cy = this.height / 2;
    const ratio = next / this.zoom;
    this.offsetX = cx - (cx - this.offsetX) * ratio;
    this.offsetY = cy - (cy - this.offsetY) * ratio;
    this.zoom = next;
    this.clampOffset();
    const grid = clusterGridForAltitude(this.altitude(), this.clusterDeg);
    if (grid !== this.clusterDeg) {
      this.clusterDeg = grid;
      this.rebuildScene();
    } else if (this.arcLimit() !== this.drawnArcLimit) {
      this.rebuildDynamic();
    }
    this.emitView();
  }

  private emitView(): void {
    this.callbacks.onView?.(this.getView());
  }

  // -------------------------------------------------------------------------
  // Geometry
  // -------------------------------------------------------------------------

  private pathOf(object: GeoPermissibleObjects): Path2D {
    const path = new Path2D();
    geoPath(this.projection, path as unknown as CanvasRenderingContext2D)(object);
    return path;
  }

  private setWorld(world: World): void {
    if (this.disposed) return;
    this.world = world;
    this.countryIndex = new CountryIndex(world);
    this.rebuildStatic();
    this.callbacks.onWorld?.(world);
    this.invalidate();
  }

  private rebuildStatic(): void {
    this.spherePath = this.pathOf({ type: "Sphere" });
    this.graticulePath = this.pathOf(geoGraticule().step([15, 15])());
    const world = this.world;
    if (!world) return;
    this.borderPath = this.pathOf({ type: "MultiLineString", coordinates: world.borders });
    this.coastPath = this.pathOf({ type: "MultiLineString", coordinates: world.coast });
    // The rings are planar lon/lat with continuous longitudes (see
    // unwrapRing): a ring that crosses the antimeridian reaches past 180
    // degrees. It is drawn once as it is and once moved by a full turn; the
    // clip to the outline of the map keeps the right part of each copy.
    const centreX = this.projection([0, 0])?.[0] ?? 0;
    const land = new Path2D();
    this.countryPaths = world.countries.map((country) => {
      const path = new Path2D();
      for (const rings of country.polygons) {
        for (const ring of rings) {
          let min = Infinity;
          let max = -Infinity;
          for (let i = 0; i < ring.length; i += 2) {
            if (ring[i]! < min) min = ring[i]!;
            if (ring[i]! > max) max = ring[i]!;
          }
          const shifts = max > 180 ? [0, -360] : min < -180 ? [0, 360] : [0];
          for (const shift of shifts) {
            for (let i = 0; i < ring.length; i += 2) {
              const lon = ring[i]! + shift;
              const lat = ring[i + 1]!;
              // In this projection x is linear in longitude along a parallel,
              // so a longitude past the edge can be extrapolated.
              const edge = this.projection([clamp(lon, -180, 180), lat]);
              if (!edge) continue;
              const x = Math.abs(lon) > 180 ? centreX + (edge[0] - centreX) * (Math.abs(lon) / 180) : edge[0];
              if (i === 0) path.moveTo(x, edge[1]);
              else path.lineTo(x, edge[1]);
            }
            path.closePath();
          }
        }
      }
      land.addPath(path);
      return path;
    });
    this.landPath = land;
    this.rebuildNight();
  }

  private rebuildNight(): void {
    const sun = subsolarPoint(this.fixedTimeMs ?? Date.now());
    const centre: [number, number] = [sun.lon > 0 ? sun.lon - 180 : sun.lon + 180, -sun.lat];
    // Three nested caps give the terminator a soft edge: sunset, civil and nautical twilight.
    this.nightPaths = [90, 84, 78].map((radius) => this.pathOf(geoCircle().center(centre).radius(radius).precision(2)()));
  }

  private rebuildScene(): void {
    this.scene = buildScene(this.data, this.layers, { clusterDeg: this.clusterDeg, timeMs: this.fixedTimeMs ?? Date.now(), cables: this.cables });
    this.rebuildDynamic();
    this.invalidate();
  }

  private rebuildDynamic(): void {
    const scene = this.scene;
    this.markXY = new Float32Array(scene.marks.length * 2);
    scene.marks.forEach((mark, index) => {
      const point = this.projection([mark.lon, mark.lat]);
      this.markXY[index * 2] = point ? point[0] : NaN;
      this.markXY[index * 2 + 1] = point ? point[1] : NaN;
    });
    this.ringPaths = scene.rings.map((ring) =>
      this.pathOf(
        geoCircle()
          .center([ring.lon, ring.lat])
          .radius(Math.min(75, (ring.radiusKm / EARTH_RADIUS_KM) * RAD))
          .precision(2)(),
      ),
    );
    const groups = new Map<string, { state: ObservedState; estimate: boolean; lines: number[][][] }>();
    const limit = this.arcLimit();
    this.drawnArcLimit = limit;
    for (const arc of limit < scene.arcs.length ? scene.arcs.slice(0, limit) : scene.arcs) {
      const key = `${arc.state}|${arc.estimate}`;
      let group = groups.get(key);
      if (!group) {
        group = { state: arc.state, estimate: arc.estimate, lines: [] };
        groups.set(key, group);
      }
      group.lines.push([
        [arc.fromLon, arc.fromLat],
        [arc.toLon, arc.toLat],
      ]);
    }
    // d3 interpolates each line along the great circle and cuts it at the edge of the map.
    this.arcGroups = [...groups.values()].map((group) => ({ state: group.state, estimate: group.estimate, path: this.pathOf({ type: "MultiLineString", coordinates: group.lines }) }));
    this.cablePath = this.pathOf({ type: "MultiLineString", coordinates: scene.cables.map((cable) => cable.path) });
  }

  private hatchPattern(): CanvasPattern | null {
    if (this.hatch) return this.hatch;
    const size = 8 * this.pixelRatio;
    const tile = document.createElement("canvas");
    tile.width = tile.height = size;
    const ctx = tile.getContext("2d");
    if (!ctx) return null;
    ctx.fillStyle = toCss(this.theme.noData, 0.5);
    ctx.fillRect(0, 0, size, size);
    ctx.strokeStyle = toCss(this.theme.text3, 0.75);
    ctx.lineWidth = this.pixelRatio;
    ctx.beginPath();
    for (const shift of [-size, 0, size]) {
      ctx.moveTo(shift, size);
      ctx.lineTo(shift + size, 0);
    }
    ctx.stroke();
    this.hatch = this.ctx.createPattern(tile, "repeat");
    return this.hatch;
  }

  // -------------------------------------------------------------------------
  // Frame loop
  // -------------------------------------------------------------------------

  private invalidate(render = true): void {
    if (render) this.needsRender = true;
    if (this.rafId !== 0 || this.disposed || !this.visible) return;
    this.rafId = requestAnimationFrame(this.tick);
  }

  private setHovered(ref: EntityRef | null): void {
    const before = this.hovered ? entityKey(this.hovered) : null;
    const after = ref ? entityKey(ref) : null;
    if (before === after) return;
    this.hovered = ref;
    this.callbacks.onHover?.(ref);
    this.invalidate();
  }

  private readonly tick = (nowMs: number): void => {
    this.rafId = 0;
    if (this.disposed || !this.visible) return;
    const started = performance.now();
    const dt = this.lastTickMs === 0 ? 0 : Math.min(0.1, (nowMs - this.lastTickMs) / 1000);
    this.lastTickMs = nowMs;
    let again = false;

    if (this.zoom !== this.targetZoom) {
      const k = 1 - Math.exp(-dt * 14);
      let next = Math.exp(Math.log(this.zoom) + (Math.log(this.targetZoom) - Math.log(this.zoom)) * k);
      if (Math.abs(next - this.targetZoom) < this.targetZoom * 0.002) next = this.targetZoom;
      this.applyZoom(next);
      this.needsRender = true;
      again = true;
    }

    const hasData = this.scene.marks.length + this.scene.rings.length + this.scene.arcs.length > 0;
    const targetOpacity = hasData ? 1 : 0;
    if (this.dataOpacity !== targetOpacity) {
      this.dataOpacity = this.reducedMotion || !hasData ? targetOpacity : Math.min(1, this.dataOpacity + dt / 0.45);
      this.needsRender = true;
      again = this.dataOpacity !== targetOpacity;
    }

    this.pulses = this.pulses.filter((pulse) => nowMs - pulse.start < PULSE_MS);
    if (this.pulses.length > 0) {
      this.needsRender = true;
      again = true;
    }
    const ambient = !this.reducedMotion && (this.arcGroups.length > 0 || this.scene.rings.some((ring) => ring.confirmed));
    if (ambient) {
      again = true;
      if (nowMs - this.lastRenderMs >= AMBIENT_FRAME_MS) this.needsRender = true;
    }
    if (this.continuous) {
      this.needsRender = true;
      again = true;
    }

    if (this.pendingPointer && this.pointerInside) {
      const { x, y, tolerance } = this.pendingPointer;
      this.pendingPointer = null;
      this.setHovered(this.pickAt(x, y, tolerance));
    }

    if (this.needsRender) {
      this.needsRender = false;
      this.draw(nowMs);
      this.lastRenderMs = nowMs;
      this.stats.frames++;
      this.stats.cpuMs = performance.now() - started;
      this.stats.at = nowMs;
      this.callbacks.onFrame?.(this.stats);
    }
    if (again) this.invalidate(false);
    else this.lastTickMs = 0;
  };

  // -------------------------------------------------------------------------
  // Drawing
  // -------------------------------------------------------------------------

  private draw(nowMs: number): void {
    const { ctx, theme, zoom, pixelRatio: ratio } = this;
    const motion = this.reducedMotion ? 0 : 1;
    const seconds = nowMs / 1000;
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, this.canvas.width, this.canvas.height);
    // Map space: projected coordinates, scaled and moved by the view.
    const mapSpace = (): void => ctx.setTransform(zoom * ratio, 0, 0, zoom * ratio, this.offsetX * ratio, this.offsetY * ratio);
    const px = 1 / zoom;

    mapSpace();
    ctx.fillStyle = toCss(mixColor(theme.space, theme.bg, 0.7));
    ctx.fill(this.spherePath);
    ctx.save();
    ctx.clip(this.spherePath);

    ctx.fillStyle = toCss(mixColor(theme.surface, theme.surface3, 0.55));
    ctx.fill(this.landPath);

    this.drawCountryFills(px);

    if (this.layers.daynight) {
      ctx.fillStyle = toCss(theme.space, 0.16);
      for (const path of this.nightPaths) ctx.fill(path);
    }

    ctx.lineWidth = px;
    ctx.strokeStyle = toCss(theme.graticule);
    ctx.stroke(this.graticulePath);
    ctx.strokeStyle = toCss(theme.border, 0.8);
    ctx.stroke(this.borderPath);
    ctx.strokeStyle = toCss(theme.border, 1.15);
    ctx.stroke(this.coastPath);

    ctx.globalAlpha = this.dataOpacity;
    if (this.scene.cables.length > 0) {
      ctx.lineWidth = 1.2 * px;
      ctx.strokeStyle = toCss(theme.info, 0.55);
      ctx.stroke(this.cablePath);
    }

    // Incident areas.
    this.scene.rings.forEach((ring, index) => {
      const path = this.ringPaths[index];
      if (!path) return;
      const color = theme.severity[ring.severity];
      const key = entityKey(ring.ref);
      const emphasis = this.isSelected(key) ? 1 : this.isHovered(key) ? 0.5 : 0;
      const breathe = ring.confirmed && motion ? 0.5 + 0.5 * Math.sin((seconds / 3.6 + index * 0.382) * Math.PI * 2) : 0.5;
      ctx.fillStyle = toCss(color, (ring.confirmed ? 0.06 + 0.05 * breathe : 0.045) * (1 + emphasis * 0.6));
      ctx.fill(path);
      ctx.lineWidth = (1.3 + (ring.confirmed ? 0.4 : 0) + emphasis * 0.9) * px;
      ctx.strokeStyle = toCss(color, ring.confirmed ? 0.95 : 0.7);
      ctx.stroke(path);
    });

    // Links: measured ones as a line with a brighter stretch travelling along, estimates dashed.
    ctx.lineCap = "butt";
    for (const group of this.arcGroups) {
      const color = stateColor(theme, group.state, "link");
      ctx.lineWidth = 1.15 * px;
      if (group.estimate) {
        ctx.setLineDash([4 * px, 5 * px]);
        ctx.lineDashOffset = -seconds * 9 * motion * px;
        ctx.strokeStyle = toCss(color, 0.62);
        ctx.stroke(group.path);
      } else {
        ctx.setLineDash([]);
        ctx.strokeStyle = toCss(color, 0.33);
        ctx.stroke(group.path);
        ctx.setLineDash([14 * px, 20 * px]);
        ctx.lineDashOffset = -seconds * 9 * motion * px;
        ctx.strokeStyle = toCss(color, 0.6);
        ctx.stroke(group.path);
      }
    }
    ctx.setLineDash([]);
    this.drawHighlightedArc(px);
    ctx.restore();

    // Marks are drawn in screen space so that they keep their size.
    ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
    ctx.globalAlpha = this.dataOpacity;
    this.drawPulses(nowMs);
    this.drawMarks();
    ctx.globalAlpha = 1;

    mapSpace();
    ctx.lineWidth = px;
    ctx.strokeStyle = toCss(theme.lineStrong);
    ctx.stroke(this.spherePath);
  }

  private isHovered(key: string): boolean {
    return this.hovered !== null && entityKey(this.hovered) === key;
  }

  private isSelected(key: string): boolean {
    return this.selected !== null && entityKey(this.selected) === key;
  }

  private drawCountryFills(px: number): void {
    const world = this.world;
    if (!world) return;
    const { ctx, theme } = this;
    const key = this.layers.choropleth;
    const records = new Map((this.data?.countries ?? []).map((country) => [country.code, country]));
    if (key && records.size > 0) {
      const pattern = this.hatchPattern();
      pattern?.setTransform(new DOMMatrix().scale(px / this.pixelRatio));
      world.countries.forEach((country, index) => {
        const path = this.countryPaths[index];
        if (!path) return;
        const fill = countryFill(country.code ? records.get(country.code) : undefined, key);
        const color = fillColor(theme, fill);
        if (color) ctx.fillStyle = toCss(color, fill.kind === "state" ? 0.5 : 0.66);
        else if (pattern) ctx.fillStyle = pattern;
        else return;
        ctx.fill(path);
      });
    } else if (!key) {
      for (const [code, severity] of this.scene.incidentCountries) {
        const path = this.countryPaths[world.byCode.get(code) ?? -1];
        if (!path) continue;
        ctx.fillStyle = toCss(theme.severity[severity], 0.16);
        ctx.fill(path);
      }
    }
    for (const [ref, strength] of [
      [this.hovered, 0.08],
      [this.selected, 0.16],
    ] as const) {
      if (ref?.type !== "country") continue;
      const path = this.countryPaths[countryIndexOf(world, ref.id)];
      if (!path) continue;
      ctx.fillStyle = toCss(theme.text, strength);
      ctx.fill(path);
    }
  }

  private drawHighlightedArc(px: number): void {
    for (const ref of [this.hovered, this.selected]) {
      if (ref?.type !== "link") continue;
      const arc = this.scene.arcs.find((item) => item.ref.id === ref.id);
      if (!arc) continue;
      this.ctx.lineWidth = 2 * px;
      this.ctx.strokeStyle = toCss(stateColor(this.theme, arc.state, "link"));
      this.ctx.stroke(
        this.pathOf({
          type: "LineString",
          coordinates: [
            [arc.fromLon, arc.fromLat],
            [arc.toLon, arc.toLat],
          ],
        }),
      );
    }
  }

  private drawPulses(nowMs: number): void {
    const ctx = this.ctx;
    const scale = this.markScale();
    for (const pulse of this.pulses) {
      const t = (nowMs - pulse.start) / PULSE_MS;
      if (t < 0 || t >= 1) continue;
      const eased = 1 - (1 - t) * (1 - t);
      ctx.beginPath();
      ctx.arc(pulse.x * this.zoom + this.offsetX, pulse.y * this.zoom + this.offsetY, Math.max(pulse.radius * scale, 1.6) + 2 + eased * 13, 0, Math.PI * 2);
      ctx.lineWidth = 1.2;
      ctx.strokeStyle = toCss(pulse.color, (1 - t) * (1 - t) * 0.85);
      ctx.stroke();
    }
  }

  private drawMarks(): void {
    const { ctx, theme, zoom } = this;
    const scale = this.markScale();
    const halo = toCss(theme.space, 0.6);
    const marks = this.scene.marks;
    for (let i = 0; i < marks.length; i++) {
      const mark = marks[i]!;
      const x = this.markXY[i * 2]! * zoom + this.offsetX;
      const y = this.markXY[i * 2 + 1]! * zoom + this.offsetY;
      const r = Math.max(mark.radius * scale, 1.6);
      if (!(x > -r - 8 && y > -r - 8 && x < this.width + r + 8 && y < this.height + r + 8)) continue;
      const color = markColor(theme, mark);
      ctx.beginPath();
      shapePath(ctx, mark, x, y, r);
      ctx.lineJoin = "miter";
      // Dark edge against bright ground, like on the globe.
      ctx.lineWidth = 2.6;
      ctx.strokeStyle = halo;
      ctx.stroke();
      if (mark.hollow) {
        ctx.fillStyle = toCss(color, 0.2 * mark.opacity);
        ctx.fill();
        ctx.lineWidth = 1.5;
        ctx.strokeStyle = toCss(color, mark.opacity);
        ctx.stroke();
      } else {
        ctx.fillStyle = toCss(color, mark.opacity);
        ctx.fill();
      }
      const key = entityKey(mark.ref);
      const emphasis = this.isSelected(key) ? 1 : this.isHovered(key) ? 0.55 : 0;
      if (emphasis > 0) {
        ctx.beginPath();
        ctx.arc(x, y, r + 4, 0, Math.PI * 2);
        ctx.lineWidth = 1.1;
        ctx.strokeStyle = toCss(theme.text, emphasis);
        ctx.stroke();
      }
    }
  }
}

function shapePath(ctx: CanvasRenderingContext2D, mark: SceneMark, x: number, y: number, r: number): void {
  switch (mark.shape) {
    case SHAPE.square: {
      const h = r * 0.86;
      ctx.rect(x - h, y - h, h * 2, h * 2);
      break;
    }
    case SHAPE.diamond: {
      const h = r * 1.13;
      ctx.moveTo(x, y - h);
      ctx.lineTo(x + h, y);
      ctx.lineTo(x, y + h);
      ctx.lineTo(x - h, y);
      ctx.closePath();
      break;
    }
    case SHAPE.triangle: {
      const h = r * 1.08;
      ctx.moveTo(x, y - h * 1.03);
      ctx.lineTo(x + h, y + h * 0.7);
      ctx.lineTo(x - h, y + h * 0.7);
      ctx.closePath();
      break;
    }
    case SHAPE.cross: {
      const w = r * 0.26;
      ctx.rect(x - r, y - w, r * 2, w * 2);
      ctx.rect(x - w, y - r, w * 2, r * 2);
      break;
    }
    default:
      ctx.arc(x, y, r, 0, Math.PI * 2);
  }
}

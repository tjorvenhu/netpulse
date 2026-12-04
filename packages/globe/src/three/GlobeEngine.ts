import { Matrix4, PerspectiveCamera, Scene as ThreeScene, Vector3, WebGLRenderer, type Texture } from "three";
import { clusterGridForAltitude } from "../core/cluster";
import { CountryIndex, graticuleLines, linesToSegments, type World } from "../core/countries";
import { countryIndexOf } from "../core/entities";
import { DEG, RAD, clamp, latLonToVec3, vec3ToLatLon, type LatLon } from "../core/geo";
import { OrbitState } from "../core/orbit";
import { pickScene, type Projector } from "../core/picking";
import { pickQuality, type DeviceCapabilities, type QualityProfile, type TextureTier } from "../core/quality";
import { countryFill, fillAlpha, fillColor } from "../core/scales";
import { buildScene, type Scene } from "../core/scene";
import { subsolarPoint } from "../core/sun";
import { withAlpha, type GlobeTheme } from "../core/theme";
import type { CellActivity, EntityRef, GlobeCable, GlobeData, GlobeLayers, GlobeQuality, GlobeViewState } from "../types";
import { DEFAULT_LAYERS } from "../types";
import type { RendererAdapter } from "../view/adapter";
import { assetUrl, buildFillGeometry, disposeTexture, loadEarthTexture, loadWorld } from "./assets";
import { ArcLayer, createSharedUniforms, DEFAULT_LOOK, EarthLayer, FillLayer, LineLayer, MarkLayer, PulseLayer, refKey, RingLayer, type EarthLook, type SharedUniforms } from "./layers";

/** The part of WebGLRenderer the engine uses. Tests pass a stand-in. */
export interface RendererLike {
  render(scene: ThreeScene, camera: PerspectiveCamera): void;
  setSize(width: number, height: number, updateStyle?: boolean): void;
  setPixelRatio(ratio: number): void;
  setClearColor(color: number, alpha: number): void;
  dispose(): void;
  info: { render: { calls: number; triangles: number } };
  capabilities: { maxTextureSize: number; getMaxAnisotropy(): number };
  getContext(): WebGL2RenderingContext | WebGLRenderingContext | null;
}

export interface FrameStats {
  /** Frames rendered since the engine started. */
  frames: number;
  /** Milliseconds spent in the last frame on the main thread (update and draw calls). */
  cpuMs: number;
  calls: number;
  triangles: number;
  /** performance.now() of the last rendered frame. */
  at: number;
}

export interface EngineCallbacks {
  /** After every rendered frame. Overlays reposition themselves here. */
  onFrame?(stats: FrameStats): void;
  onView?(view: GlobeViewState): void;
  onHover?(ref: EntityRef | null): void;
  /** The base textures are on screen. */
  onReady?(): void;
  onWorld?(world: World): void;
  onContextLost?(): void;
  onContextRestored?(): void;
  onAssetError?(error: unknown): void;
}

export interface EngineOptions {
  canvas: HTMLCanvasElement;
  assetBaseUrl: string;
  quality: GlobeQuality;
  theme: GlobeTheme;
  initialView: GlobeViewState;
  callbacks?: EngineCallbacks;
  /** Replaces the WebGL renderer. For tests. */
  createRenderer?: (canvas: HTMLCanvasElement, antialias: boolean) => RendererLike;
  /** Replaces requestAnimationFrame. For tests. */
  scheduler?: { request(callback: (now: number) => void): number; cancel(id: number): void };
  /** Skips loading textures and geometry. For tests. */
  skipAssets?: boolean;
}

const BASE_FOV = 40;
/** Ambient animation (arc dashes, incident echo) is slow; half the frame rate is enough for it. */
const AMBIENT_FRAME_MS = 30;
const SUN_UPDATE_MS = 30_000;
/** World units per CSS pixel at the reference view: altitude 2.4 in a 900 px high landscape viewport. */
const REFERENCE_PX_WORLD = 0.00194;
/** World units per CSS pixel below which the detailed coastlines are drawn (about altitude 1.4 at 900 px height). */
const FINE_LINES_PX_WORLD = 0.00115;

function deviceCapabilities(renderer: RendererLike): DeviceCapabilities {
  let name = "";
  const gl = renderer.getContext();
  if (gl) {
    const info = gl.getExtension("WEBGL_debug_renderer_info");
    name = String(info ? gl.getParameter(info.UNMASKED_RENDERER_WEBGL) : gl.getParameter(gl.RENDERER));
  }
  const nav = typeof navigator === "undefined" ? undefined : (navigator as Navigator & { deviceMemory?: number });
  const coarse = typeof matchMedia === "function" && matchMedia("(pointer: coarse)").matches;
  return {
    maxTextureSize: renderer.capabilities.maxTextureSize,
    renderer: name,
    deviceMemory: nav?.deviceMemory,
    hardwareConcurrency: nav?.hardwareConcurrency ?? 4,
    coarsePointer: coarse,
    screenMin: typeof screen === "undefined" ? 1080 : Math.min(screen.width, screen.height),
  };
}

/**
 * The WebGL globe: owns the renderer, the camera, the layers and the frame
 * loop. It renders on demand. A frame is drawn only when the view, the data
 * or an animation changed, and never while the globe is hidden.
 */
export class GlobeEngine implements RendererAdapter, Projector {
  readonly orbit: OrbitState;
  readonly profile: QualityProfile;
  readonly rendererName: string;
  readonly stats: FrameStats = { frames: 0, cpuMs: 0, calls: 0, triangles: 0, at: 0 };
  /** Draws every frame regardless of changes. Only for measuring. */
  continuous = false;
  world: World | null = null;
  scene: Scene;

  private readonly renderer: RendererLike;
  private readonly canvas: HTMLCanvasElement;
  private readonly three = new ThreeScene();
  private readonly camera = new PerspectiveCamera(BASE_FOV, 1, 0.01, 10);
  private readonly viewProjection = new Matrix4();
  private readonly inverseViewProjection = new Matrix4();
  private readonly shared: SharedUniforms = createSharedUniforms();
  private readonly earth: EarthLayer;
  private readonly graticule: LineLayer;
  private readonly coast: LineLayer;
  private readonly borders: LineLayer;
  /** Detailed lines, shown instead of the coarse ones once the view is close enough to resolve them. */
  private readonly coastFine: LineLayer;
  private readonly bordersFine: LineLayer;
  private fineLines = false;
  private readonly cableLines: LineLayer;
  private readonly fills: FillLayer;
  private readonly marks: MarkLayer;
  private readonly pulses: PulseLayer;
  private readonly rings: RingLayer;
  private readonly arcs: ArcLayer;
  private readonly callbacks: EngineCallbacks;
  private readonly scheduler: NonNullable<EngineOptions["scheduler"]>;
  private readonly abort = new AbortController();
  private readonly assetBaseUrl: string;
  private readonly initialView: GlobeViewState;

  private theme: GlobeTheme;
  private data: Partial<GlobeData> | undefined;
  private layers: GlobeLayers = DEFAULT_LAYERS;
  private cables: readonly GlobeCable[] | undefined;
  private countryIndex: CountryIndex | null = null;
  private clusterDeg: number;
  private arcLimit: number;
  private hovered: EntityRef | null = null;
  private selected: EntityRef | null = null;

  private width = 1;
  private height = 1;
  private pixelRatio = 1;
  private rafId = 0;
  private wakeTimer: ReturnType<typeof setTimeout> | undefined;
  private sunTimer: ReturnType<typeof setInterval> | undefined;
  private lastTickMs = 0;
  private lastRenderMs = -Infinity;
  private readonly startMs: number;
  private needsRender = true;
  private viewDirty = true;
  private visible = true;
  private contextLost = false;
  private disposed = false;
  private reducedMotion = false;
  private fixedTimeMs: number | null = null;
  private dataOpacityTarget = 0;
  private texturedTarget = 0;
  private dayNightTarget = 1;
  private pendingPointer: { x: number; y: number; tolerance: number } | null = null;
  private pointerInside = false;
  private fillBuild = 0;
  private readonly lastPulse = new Map<string, number>();
  private drawnCables: readonly GlobeCable[] | undefined | null = null;

  private readonly v = new Vector3();
  private readonly tmp = [0, 0, 0];

  constructor(options: EngineOptions) {
    this.canvas = options.canvas;
    this.callbacks = options.callbacks ?? {};
    this.theme = options.theme;
    this.assetBaseUrl = options.assetBaseUrl;
    this.initialView = options.initialView;
    this.scheduler = options.scheduler ?? {
      request: (callback) => requestAnimationFrame(callback),
      cancel: (id) => cancelAnimationFrame(id),
    };
    this.startMs = performance.now();

    // Multisampling is only worth its cost on low density screens; at 2x the
    // shaders' own edge smoothing is enough.
    const antialias = (typeof devicePixelRatio === "number" ? devicePixelRatio : 1) < 1.75;
    this.renderer = options.createRenderer
      ? options.createRenderer(options.canvas, antialias)
      : new WebGLRenderer({ canvas: options.canvas, antialias, alpha: true, premultipliedAlpha: true, powerPreference: "high-performance", stencil: false });
    this.renderer.setClearColor(0x000000, 0);

    const caps = deviceCapabilities(this.renderer);
    this.rendererName = caps.renderer;
    this.profile = pickQuality(options.quality, caps);

    this.orbit = new OrbitState(options.initialView);
    this.clusterDeg = clusterGridForAltitude(this.orbit.altitude);
    this.arcLimit = this.arcLimitFor(this.orbit.altitude);
    this.scene = buildScene(undefined, this.layers, { clusterDeg: this.clusterDeg, timeMs: Date.now() });

    this.earth = new EarthLayer(this.profile.sphereSegments, { relief: this.profile.relief, specular: this.profile.specular });
    this.graticule = new LineLayer(this.shared, 1, 3);
    this.coast = new LineLayer(this.shared, 1, 4);
    this.borders = new LineLayer(this.shared, 1, 4);
    this.coastFine = new LineLayer(this.shared, 1, 4);
    this.bordersFine = new LineLayer(this.shared, 1, 4);
    this.coastFine.shown = false;
    this.bordersFine.shown = false;
    this.cableLines = new LineLayer(this.shared, 1.2, 4, true);
    this.fills = new FillLayer(this.shared);
    this.rings = new RingLayer(this.shared);
    this.pulses = new PulseLayer(this.shared);
    this.marks = new MarkLayer(this.shared);
    this.arcs = new ArcLayer(this.shared, this.profile.arcSegments);
    this.three.add(
      this.earth.halo,
      this.earth.mesh,
      this.fills.mesh,
      this.graticule.mesh,
      this.coast.mesh,
      this.borders.mesh,
      this.coastFine.mesh,
      this.bordersFine.mesh,
      this.cableLines.mesh,
      this.rings.mesh,
      this.pulses.mesh,
      this.marks.mesh,
      this.arcs.mesh,
    );
    this.graticule.setSegments(linesToSegments(graticuleLines(15), 2));
    this.applyTheme();
    this.updateSun();

    options.canvas.addEventListener("webglcontextlost", this.onContextLost);
    options.canvas.addEventListener("webglcontextrestored", this.onContextRestored);

    if (!options.skipAssets) void this.loadAssets();
    this.setTime(null);
    this.invalidate();
  }

  // -------------------------------------------------------------------------
  // Inputs from the component
  // -------------------------------------------------------------------------

  setSize(width: number, height: number, devicePixelRatio: number): void {
    const ratio = Math.min(Math.max(devicePixelRatio, 1), this.profile.maxPixelRatio);
    if (width === this.width && height === this.height && ratio === this.pixelRatio) return;
    this.width = Math.max(1, width);
    this.height = Math.max(1, height);
    this.pixelRatio = ratio;
    this.renderer.setPixelRatio(ratio);
    this.renderer.setSize(this.width, this.height, false);
    this.shared.uViewport.value.set(this.width * ratio, this.height * ratio);
    this.shared.uPixelRatio.value = ratio;
    const aspect = this.width / this.height;
    this.camera.aspect = aspect;
    // In a portrait viewport the horizontal angle is the limiting one.
    this.camera.fov = aspect >= 1 ? BASE_FOV : 2 * Math.atan(Math.tan((BASE_FOV * DEG) / 2) / aspect) * RAD;
    this.viewDirty = true;
    this.invalidate();
  }

  setTheme(theme: GlobeTheme): void {
    this.theme = theme;
    this.applyTheme();
    this.syncLayers();
  }

  setLook(look: Partial<EarthLook>): void {
    this.earth.setLook({ ...DEFAULT_LOOK, ...look });
    this.invalidate();
  }

  setData(data: Partial<GlobeData> | undefined, layers: GlobeLayers, cables: readonly GlobeCable[] | undefined): void {
    this.data = data;
    this.layers = layers;
    this.cables = cables;
    this.dayNightTarget = layers.daynight ? 1 : 0;
    this.rebuildScene();
  }

  /** Fixes the time (replay) or, with null, follows the clock. */
  setTime(timeMs: number | null): void {
    this.fixedTimeMs = timeMs;
    if (this.sunTimer !== undefined) clearInterval(this.sunTimer);
    this.sunTimer = undefined;
    if (timeMs === null) {
      // The sun moves a quarter of a degree per minute.
      this.sunTimer = setInterval(() => {
        this.updateSun();
        if (this.layers.bgp) this.rebuildScene();
      }, SUN_UPDATE_MS);
    }
    this.updateSun();
    if (this.layers.bgp) this.rebuildScene();
  }

  setSelected(ref: EntityRef | null): void {
    if (refKey(ref) === refKey(this.selected)) return;
    this.selected = ref;
    this.syncHighlights();
  }

  setAutoRotate(enabled: boolean): void {
    this.orbit.autoRotate = enabled;
    this.invalidate();
  }

  setReducedMotion(reduced: boolean): void {
    this.reducedMotion = reduced;
    this.orbit.reducedMotion = reduced;
    this.shared.uMotion.value = reduced ? 0 : 1;
    this.invalidate();
  }

  /** False while the globe is off screen or the tab is hidden: nothing is rendered then. */
  setVisible(visible: boolean): void {
    if (visible === this.visible) return;
    this.visible = visible;
    if (visible) {
      this.lastTickMs = 0;
      this.updateSun();
      this.invalidate();
    } else {
      this.cancelFrame();
    }
  }

  /**
   * Lets cells pulse once because new results arrived. Capped per call, and
   * skipped entirely under reduced motion or while hidden.
   */
  pulse(events: readonly CellActivity[]): void {
    if (this.reducedMotion || !this.visible || !this.layers.nodes || events.length === 0) return;
    const now = this.timeSec(performance.now());
    const table = this.marks.table;
    if (this.lastPulse.size > 2000) this.lastPulse.clear();
    let added = 0;
    for (const event of events) {
      if (added >= 24) break;
      const key = this.scene.cellOwner.get(event.cell_id) ?? `cell:${event.cell_id}`;
      const slot = table.slotOf(key);
      if (slot < 0) continue;
      // A mark pulses once and is then left alone until the ring has faded.
      const last = this.lastPulse.get(key);
      if (last !== undefined && now - last < this.pulses.duration) continue;
      const o = slot * table.stride;
      const d = table.data;
      // Only pulse what the camera can see.
      if (!this.facesCamera(d[o]!, d[o + 1]!, d[o + 2]!)) continue;
      this.lastPulse.set(key, now);
      this.pulses.add(d[o]!, d[o + 1]!, d[o + 2]!, d[o + 3]!, [d[o + 4]!, d[o + 5]!, d[o + 6]!, 1], now);
      added++;
    }
    if (added > 0) this.invalidate();
  }

  // -------------------------------------------------------------------------
  // ViewController
  // -------------------------------------------------------------------------

  dragStart(nowMs: number): void {
    this.orbit.beginDrag(nowMs);
    this.invalidate();
  }

  dragBy(dx: number, dy: number, dtSec: number, nowMs: number): void {
    // The ground follows the pointer near the centre of the view.
    const degPerPx = this.shared.uPxWorld.value * RAD * (1 + 0.3 * this.orbit.altitude);
    const stretch = 1 / Math.max(0.3, Math.cos(this.orbit.lat * DEG));
    this.orbit.drag(-dx * degPerPx * stretch, dy * degPerPx, dtSec, nowMs);
    this.viewDirty = true;
    this.invalidate();
  }

  dragEnd(nowMs: number, idleMs: number): void {
    this.orbit.endDrag(nowMs, idleMs);
    this.invalidate();
  }

  zoomBy(factor: number): void {
    this.orbit.zoomBy(factor, performance.now());
    this.viewDirty = true;
    this.invalidate();
  }

  nudge(stepX: number, stepY: number): void {
    const step = clamp(12 * this.orbit.altitude, 1.5, 15);
    this.orbit.nudge(stepX * step, stepY * step, performance.now());
    this.viewDirty = true;
    this.invalidate();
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
    return pickScene(this.scene, this, x, y, { tolerance, arcLimit: this.arcLimit, countries: this.countryIndex });
  }

  groundAt(x: number, y: number, out: LatLon): boolean {
    return this.unproject(x, y, out);
  }

  flyTo(target: Partial<GlobeViewState> & LatLon, options?: { duration?: number }): void {
    this.orbit.flyTo(target, performance.now(), options?.duration);
    this.viewDirty = true;
    this.invalidate();
  }

  resetView(): void {
    this.flyTo(this.initialView);
  }

  getView(): GlobeViewState {
    return this.orbit.view;
  }

  project(lat: number, lon: number, height: number, out: number[]): boolean;
  project(x: number, y: number, z: number, height: number, out: number[]): boolean;
  project(a: number, b: number, c: number, d: number | number[], e?: number[]): boolean {
    if (Array.isArray(d)) {
      latLonToVec3(a, b, this.tmp);
      return this.projectVector(this.tmp[0]!, this.tmp[1]!, this.tmp[2]!, c, d);
    }
    return this.projectVector(a, b, c, d, e!);
  }

  // -------------------------------------------------------------------------
  // Projector (picking)
  // -------------------------------------------------------------------------

  private projectVector(x: number, y: number, z: number, height: number, out: number[]): boolean {
    const scale = 1 + height;
    const px = x * scale;
    const py = y * scale;
    const pz = z * scale;
    const m = this.viewProjection.elements;
    const w = m[3]! * px + m[7]! * py + m[11]! * pz + m[15]!;
    if (w <= 0) return false;
    out[0] = ((m[0]! * px + m[4]! * py + m[8]! * pz + m[12]!) / w * 0.5 + 0.5) * this.width;
    out[1] = (0.5 - ((m[1]! * px + m[5]! * py + m[9]! * pz + m[13]!) / w) * 0.5) * this.height;
    const cam = this.camera.position;
    if (height === 0) return x * cam.x + y * cam.y + z * cam.z > 1;
    // A lifted point is hidden when the line of sight to it passes through the globe.
    const dx = px - cam.x;
    const dy = py - cam.y;
    const dz = pz - cam.z;
    const length = Math.hypot(dx, dy, dz);
    const along = -(cam.x * dx + cam.y * dy + cam.z * dz) / length;
    if (along <= 0 || along >= length) return true;
    const cx = cam.x + (dx / length) * along;
    const cy = cam.y + (dy / length) * along;
    const cz = cam.z + (dz / length) * along;
    return cx * cx + cy * cy + cz * cz >= 1;
  }

  unproject(sx: number, sy: number, out: LatLon): boolean {
    const v = this.v.set((sx / this.width) * 2 - 1, 1 - (sy / this.height) * 2, 0.5).applyMatrix4(this.inverseViewProjection);
    const cam = this.camera.position;
    let dx = v.x - cam.x;
    let dy = v.y - cam.y;
    let dz = v.z - cam.z;
    const length = Math.hypot(dx, dy, dz);
    dx /= length;
    dy /= length;
    dz /= length;
    const b = cam.x * dx + cam.y * dy + cam.z * dz;
    const c = cam.x * cam.x + cam.y * cam.y + cam.z * cam.z - 1;
    const discriminant = b * b - c;
    if (discriminant < 0) return false;
    const t = -b - Math.sqrt(discriminant);
    if (t <= 0) return false;
    vec3ToLatLon(cam.x + dx * t, cam.y + dy * t, cam.z + dz * t, out);
    return true;
  }

  markScale(): number {
    return this.shared.uScale.value;
  }

  // -------------------------------------------------------------------------
  // Frame loop
  // -------------------------------------------------------------------------

  /** Requests a frame. With `render` false the frame only runs pending work such as picking. */
  invalidate(render = true): void {
    if (render) this.needsRender = true;
    if (this.rafId !== 0 || this.disposed || !this.visible || this.contextLost) return;
    this.rafId = this.scheduler.request(this.tick);
  }

  private cancelFrame(): void {
    if (this.rafId !== 0) this.scheduler.cancel(this.rafId);
    this.rafId = 0;
    if (this.wakeTimer !== undefined) clearTimeout(this.wakeTimer);
    this.wakeTimer = undefined;
  }

  private timeSec(nowMs: number): number {
    return (nowMs - this.startMs) / 1000;
  }

  private readonly tick = (nowMs: number): void => {
    this.rafId = 0;
    if (this.disposed || !this.visible || this.contextLost) return;
    const started = performance.now();
    const dt = this.lastTickMs === 0 ? 0 : Math.min(0.1, (nowMs - this.lastTickMs) / 1000);
    this.lastTickMs = nowMs;
    let again = false;

    if (this.orbit.update(dt, nowMs)) {
      this.viewDirty = true;
      again = true;
    }
    if (this.stepFades(dt)) {
      this.needsRender = true;
      again = true;
    }

    const timeSec = this.timeSec(nowMs);
    if (this.pulses.active(timeSec)) {
      this.needsRender = true;
      again = true;
    }
    const ambient = !this.reducedMotion && this.shared.uOpacity.value > 0 && (this.arcs.table.count > 0 || this.rings.animated);
    if (ambient) {
      again = true;
      if (nowMs - this.lastRenderMs >= AMBIENT_FRAME_MS) this.needsRender = true;
    }
    if (this.continuous) {
      this.needsRender = true;
      again = true;
    }

    if (this.viewDirty) {
      this.updateCamera();
      this.needsRender = true;
    }
    if (this.pendingPointer && this.pointerInside) {
      const { x, y, tolerance } = this.pendingPointer;
      this.pendingPointer = null;
      this.setHovered(this.pickAt(x, y, tolerance));
    }

    if (this.needsRender) {
      this.needsRender = false;
      this.shared.uTime.value = timeSec;
      this.renderer.render(this.three, this.camera);
      this.lastRenderMs = nowMs;
      const stats = this.stats;
      stats.frames++;
      stats.calls = this.renderer.info.render.calls;
      stats.triangles = this.renderer.info.render.triangles;
      stats.cpuMs = performance.now() - started;
      stats.at = nowMs;
      this.callbacks.onFrame?.(stats);
    }

    if (again) {
      this.invalidate(false);
    } else {
      this.lastTickMs = 0;
      // Nothing moves now. Wake up when the idle rotation is due to resume.
      const resumeIn = this.orbit.autoRotateResumeIn(nowMs);
      if (resumeIn !== null && this.wakeTimer === undefined) {
        this.wakeTimer = setTimeout(() => {
          this.wakeTimer = undefined;
          this.invalidate(false);
        }, resumeIn + 16);
      }
    }
  };

  /** Eases the fades toward their targets. Returns true while one is running. */
  private stepFades(dt: number): boolean {
    let running = false;
    let changed = false;
    const step = (current: number, target: number, seconds: number): number => {
      if (current === target) return current;
      changed = true;
      if (this.reducedMotion) return target;
      running = true;
      const next = current + Math.sign(target - current) * (dt / seconds);
      return (target > current ? next >= target : next <= target) ? target : next;
    };
    this.shared.uOpacity.value = step(this.shared.uOpacity.value, this.dataOpacityTarget, 0.45);
    this.earth.textured = step(this.earth.textured, this.texturedTarget, 0.4);
    this.earth.dayNight = step(this.earth.dayNight, this.dayNightTarget, 0.5);
    if (changed) this.needsRender = true;
    return running;
  }

  private updateCamera(): void {
    this.viewDirty = false;
    const { lat, lon, altitude } = this.orbit;
    const distance = 1 + altitude;
    latLonToVec3(lat, lon, this.tmp, 0, distance);
    const camera = this.camera;
    camera.position.set(this.tmp[0]!, this.tmp[1]!, this.tmp[2]!);
    camera.up.set(0, 1, 0);
    camera.lookAt(0, 0, 0);
    camera.near = Math.max(0.002, altitude * 0.2);
    camera.far = distance + 1.6;
    camera.updateProjectionMatrix();
    camera.updateMatrixWorld();
    this.viewProjection.multiplyMatrices(camera.projectionMatrix, camera.matrixWorldInverse);
    this.inverseViewProjection.copy(this.viewProjection).invert();

    this.shared.uPxWorld.value = (2 * Math.tan((camera.fov * DEG) / 2) * altitude) / this.height;
    this.shared.uLimbFade.value = 0.05 * altitude;
    // Marks grow a little when zooming in, far less than the map does, and
    // shrink on a small globe (a phone) so that they do not cover it.
    const zoomRatio = REFERENCE_PX_WORLD / this.shared.uPxWorld.value;
    this.shared.uScale.value = clamp(zoomRatio < 1 ? zoomRatio ** 0.7 : zoomRatio ** 0.26, 0.45, 2.1);

    // Detailed coastlines only where a pixel can resolve them; from far away
    // they would be noise. The band between the two limits avoids flicker.
    const pxWorld = this.shared.uPxWorld.value;
    if (this.fineLines ? pxWorld > FINE_LINES_PX_WORLD * 1.12 : pxWorld < FINE_LINES_PX_WORLD) {
      this.fineLines = !this.fineLines;
      this.applyLineDetail();
    }

    const grid = clusterGridForAltitude(altitude, this.clusterDeg);
    const limit = this.arcLimitFor(altitude);
    if (grid !== this.clusterDeg) {
      this.clusterDeg = grid;
      this.arcLimit = limit;
      this.rebuildScene();
    } else if (limit !== this.arcLimit) {
      this.arcLimit = limit;
      this.arcs.sync(this.scene.arcs, limit, this.theme, refKey(this.hovered), refKey(this.selected));
    }
    this.callbacks.onView?.(this.orbit.view);
  }

  /** Far away only the most relevant links are drawn; the rest appears when zooming in. */
  private arcLimitFor(altitude: number): number {
    return altitude > 1.5 ? Math.round(this.profile.maxLinks * 0.3) : this.profile.maxLinks;
  }

  private applyLineDetail(): void {
    const fine = this.fineLines && this.coastFine.segmentCount > 0;
    this.coastFine.shown = fine;
    this.bordersFine.shown = fine;
    this.coast.shown = !fine;
    this.borders.shown = !fine;
  }

  private facesCamera(x: number, y: number, z: number): boolean {
    const cam = this.camera.position;
    return x * cam.x + y * cam.y + z * cam.z > 1;
  }

  // -------------------------------------------------------------------------
  // Scene
  // -------------------------------------------------------------------------

  private currentTimeMs(): number {
    return this.fixedTimeMs ?? Date.now();
  }

  private updateSun(): void {
    const sun = subsolarPoint(this.currentTimeMs());
    latLonToVec3(sun.lat, sun.lon, this.tmp);
    this.earth.sunDir.set(this.tmp[0]!, this.tmp[1]!, this.tmp[2]!);
    this.invalidate();
  }

  private rebuildScene(): void {
    this.scene = buildScene(this.data, this.layers, { clusterDeg: this.clusterDeg, timeMs: this.currentTimeMs(), cables: this.cables });
    this.syncLayers();
  }

  private syncLayers(): void {
    const { scene, theme } = this;
    const hovered = refKey(this.hovered);
    const selected = refKey(this.selected);
    this.marks.sync(scene.marks, theme, hovered, selected);
    this.rings.sync(scene.rings, theme, hovered, selected);
    this.arcs.sync(scene.arcs, this.arcLimit, theme, hovered, selected);
    const cables = this.layers.cables ? this.cables : undefined;
    if (cables !== this.drawnCables) {
      this.drawnCables = cables;
      this.cableLines.setSegments(linesToSegments(scene.cables.map((cable) => cable.path)));
    }
    this.paintCountries();
    const hasData = scene.marks.length + scene.rings.length + scene.arcs.length + scene.cables.length > 0;
    this.dataOpacityTarget = hasData ? 1 : 0;
    if (!hasData) this.shared.uOpacity.value = 0;
    this.invalidate();
  }

  private syncHighlights(): void {
    const hovered = refKey(this.hovered);
    const selected = refKey(this.selected);
    this.marks.sync(this.scene.marks, this.theme, hovered, selected);
    this.rings.sync(this.scene.rings, this.theme, hovered, selected);
    this.arcs.sync(this.scene.arcs, this.arcLimit, this.theme, hovered, selected);
    this.highlightCountries();
    this.invalidate();
  }

  private setHovered(ref: EntityRef | null): void {
    if (refKey(ref) === refKey(this.hovered)) return;
    this.hovered = ref;
    this.syncHighlights();
    this.callbacks.onHover?.(ref);
  }

  private paintCountries(): void {
    const world = this.world;
    if (!world) return;
    const key = this.layers.choropleth;
    const records = new Map((this.data?.countries ?? []).map((country) => [country.code, country]));
    const tinted = this.scene.incidentCountries;
    const theme = this.theme;
    this.fills.setPaint(
      world.countries.length,
      (index) => {
        const code = world.countries[index]!.code;
        if (key) {
          // Without any country data there is nothing to shade, not even "no data".
          if (records.size === 0) return null;
          const fill = countryFill(code ? records.get(code) : undefined, key);
          const color = fillColor(theme, fill);
          return color ? { color: withAlpha(color, fillAlpha(fill)), hatch: false } : { color: null, hatch: true };
        }
        const severity = code ? tinted.get(code) : undefined;
        return severity ? { color: withAlpha(theme.severity[severity], 0.1), hatch: false } : null;
      },
      1,
    );
    this.highlightCountries();
  }

  private highlightCountries(): void {
    const entries: [number, number][] = [];
    if (this.hovered?.type === "country") entries.push([countryIndexOf(this.world, this.hovered.id), 0.45]);
    if (this.selected?.type === "country") entries.push([countryIndexOf(this.world, this.selected.id), 1]);
    this.fills.setHighlights(entries);
  }

  private applyTheme(): void {
    const theme = this.theme;
    this.earth.setTheme(theme);
    this.fills.setTheme(theme);
    this.marks.setTheme(theme);
    this.graticule.setColor(theme.graticule);
    this.coast.setColor(theme.border, 1.15);
    this.borders.setColor(theme.border, 0.8);
    this.coastFine.setColor(theme.border, 1.15);
    this.bordersFine.setColor(theme.border, 0.8);
    this.cableLines.setColor(withAlpha(theme.info, 0.55));
    this.invalidate();
  }

  // -------------------------------------------------------------------------
  // Assets
  // -------------------------------------------------------------------------

  private async loadAssets(): Promise<void> {
    const signal = this.abort.signal;
    const anisotropy = Math.min(this.profile.anisotropy, this.renderer.capabilities.getMaxAnisotropy());
    const texture = (kind: "day" | "night" | "aux", tier: TextureTier): Promise<Texture> =>
      loadEarthTexture(assetUrl(this.assetBaseUrl, `earth-${kind}-${tier}.webp`), kind === "day" ? "color" : "gray", anisotropy, signal);
    try {
      // First paint: the small tier of everything, in parallel.
      const worldLow = loadWorld(assetUrl(this.assetBaseUrl, "countries-110m.json"), signal).then((world) => this.setWorld(world, false));
      // If the textures fail first, worldLow is never awaited below; its error is reported through the textures.
      worldLow.catch(() => undefined);
      const [day, night, aux] = await Promise.all([texture("day", "2k"), texture("night", "2k"), texture("aux", "2k")]);
      if (this.disposed) return;
      this.earth.setTextures(day, night, aux);
      this.texturedTarget = 1;
      this.invalidate();
      this.callbacks.onReady?.();
      await worldLow;

      // Then the sharp tier, one piece at a time so that uploads do not pile up in one frame.
      await new Promise((resolve) => setTimeout(resolve, 250));
      const upgrades: [slot: "uDay" | "uNight" | "uAux", kind: "day" | "night" | "aux", tier: TextureTier][] = [
        ["uDay", "day", this.profile.day],
        ["uNight", "night", this.profile.night],
        ["uAux", "aux", this.profile.aux],
      ];
      for (const [slot, kind, tier] of upgrades) {
        if (tier === "2k" || this.disposed) continue;
        const sharp = await texture(kind, tier);
        if (this.disposed) {
          disposeTexture(sharp);
          return;
        }
        const previous = this.earth.setTexture(slot, sharp);
        if (previous) disposeTexture(previous);
        this.invalidate();
      }
      if (this.profile.geo === "50m" && !this.disposed) {
        this.setWorld(await loadWorld(assetUrl(this.assetBaseUrl, "countries-50m.json"), signal), true);
      }
    } catch (error) {
      if (!signal.aborted) this.callbacks.onAssetError?.(error);
    }
  }

  private setWorld(world: World, fine: boolean): void {
    if (this.disposed) return;
    this.world = world;
    this.countryIndex = new CountryIndex(world);
    (fine ? this.coastFine : this.coast).setSegments(linesToSegments(world.coast));
    (fine ? this.bordersFine : this.borders).setSegments(linesToSegments(world.borders));
    this.applyLineDetail();
    this.callbacks.onWorld?.(world);
    this.invalidate();
    const build = ++this.fillBuild;
    buildFillGeometry(world, this.profile.fillEdgeDeg, this.abort.signal).then(
      (geometry) => {
        // A newer world (the detailed one) may have replaced this one meanwhile.
        if (!geometry || this.disposed || build !== this.fillBuild) return;
        this.fills.setGeometry(geometry.positions, geometry.countries);
        this.paintCountries();
        this.invalidate();
      },
      (err: unknown) => {
        // Disposing the globe aborts the build on purpose.
        if (this.disposed || (err instanceof DOMException && err.name === "AbortError")) return;
        this.callbacks.onAssetError?.(err);
      },
    );
  }

  // -------------------------------------------------------------------------
  // Lifecycle
  // -------------------------------------------------------------------------

  private readonly onContextLost = (): void => {
    this.contextLost = true;
    this.cancelFrame();
    this.callbacks.onContextLost?.();
  };

  private readonly onContextRestored = (): void => {
    // three re-creates programs, buffers and textures from the data it still holds.
    this.contextLost = false;
    this.lastTickMs = 0;
    this.viewDirty = true;
    this.invalidate();
    this.callbacks.onContextRestored?.();
  };

  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    this.abort.abort();
    this.cancelFrame();
    if (this.sunTimer !== undefined) clearInterval(this.sunTimer);
    this.canvas.removeEventListener("webglcontextlost", this.onContextLost);
    this.canvas.removeEventListener("webglcontextrestored", this.onContextRestored);
    for (const texture of this.earth.textures()) disposeTexture(texture);
    this.earth.dispose();
    this.graticule.dispose();
    this.coast.dispose();
    this.borders.dispose();
    this.coastFine.dispose();
    this.bordersFine.dispose();
    this.cableLines.dispose();
    this.fills.dispose();
    this.marks.dispose();
    this.pulses.dispose();
    this.rings.dispose();
    this.arcs.dispose();
    this.renderer.dispose();
  }

  /** Scene graph, for tests. */
  get objects(): { earth: EarthLayer; marks: MarkLayer; rings: RingLayer; arcs: ArcLayer; fills: FillLayer; borders: LineLayer; coast: LineLayer; cables: LineLayer; pulses: PulseLayer } {
    return { earth: this.earth, marks: this.marks, rings: this.rings, arcs: this.arcs, fills: this.fills, borders: this.borders, coast: this.coast, cables: this.cableLines, pulses: this.pulses };
  }
}

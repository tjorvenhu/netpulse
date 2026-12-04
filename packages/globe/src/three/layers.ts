import {
  BackSide,
  BufferAttribute,
  BufferGeometry,
  ClampToEdgeWrapping,
  DataTexture,
  DoubleSide,
  DynamicDrawUsage,
  InstancedBufferGeometry,
  InstancedInterleavedBuffer,
  InterleavedBufferAttribute,
  Mesh,
  NearestFilter,
  RGBAFormat,
  ShaderMaterial,
  SphereGeometry,
  UnsignedByteType,
  Vector2,
  Vector3,
  Vector4,
  type IUniform,
  type Texture,
} from "three";
import { InstanceTable } from "../core/instanceTable";
import { EARTH_RADIUS_KM, latLonToVec3 } from "../core/geo";
import { arcHeight, entityKey, markColor, type SceneArc, type SceneMark, type SceneRing } from "../core/scene";
import { mixColor, stateColor, type GlobeTheme, type Rgba } from "../core/theme";
import type { EntityRef } from "../types";
import * as glsl from "./shaders";

/** Uniforms that every layer reads. One object per engine, shared by reference. */
export interface SharedUniforms {
  uViewport: IUniform<Vector2>;
  uPixelRatio: IUniform<number>;
  /** World units per CSS pixel at the point of the surface nearest to the camera. */
  uPxWorld: IUniform<number>;
  uLimbFade: IUniform<number>;
  uTime: IUniform<number>;
  /** 1 normally, 0 under reduced motion: freezes every ambient animation. */
  uMotion: IUniform<number>;
  /** Zoom dependent factor on mark radii. */
  uScale: IUniform<number>;
  /** Fades the data layers in when the first data arrives. */
  uOpacity: IUniform<number>;
}

export function createSharedUniforms(): SharedUniforms {
  return {
    uViewport: { value: new Vector2(1, 1) },
    uPixelRatio: { value: 1 },
    uPxWorld: { value: 0.001 },
    uLimbFade: { value: 0.1 },
    uTime: { value: 0 },
    uMotion: { value: 1 },
    uScale: { value: 1 },
    uOpacity: { value: 0 },
  };
}

const setVec3 = (target: Vector3, color: Rgba): void => void target.set(color[0], color[1], color[2]);

function material(vertexShader: string, fragmentShader: string, uniforms: Record<string, IUniform>, extra: Partial<ShaderMaterial> = {}): ShaderMaterial {
  const result = new ShaderMaterial({
    vertexShader,
    fragmentShader,
    uniforms,
    transparent: true,
    depthTest: false,
    depthWrite: false,
  });
  Object.assign(result, extra);
  return result;
}

// ---------------------------------------------------------------------------
// Instancing helper
// ---------------------------------------------------------------------------

/**
 * three remembers the size of the first instanced buffer it sees on a
 * geometry (`_maxInstanceCount`) and never draws more instances than that,
 * even after the buffer was replaced by a larger one. There is no public way
 * to reset it short of disposing the geometry, which would also drop the
 * buffers shared with other layers. Call this whenever an instanced buffer
 * of a geometry is replaced.
 */
function forgetInstanceLimit(geometry: InstancedBufferGeometry): void {
  (geometry as { _maxInstanceCount?: number })._maxInstanceCount = undefined;
}

type Layout = readonly (readonly [name: string, size: number])[];

/** Connects an InstanceTable to the instanced attributes of a geometry and uploads only what changed. */
export class InstanceBinding {
  readonly geometry = new InstancedBufferGeometry();
  private buffer!: InstancedInterleavedBuffer;
  private generation = -1;

  constructor(
    base: BufferGeometry,
    readonly table: InstanceTable,
    private readonly layout: Layout,
  ) {
    this.geometry.index = base.index;
    for (const name of Object.keys(base.attributes)) this.geometry.setAttribute(name, base.attributes[name]!);
    this.rebind();
    this.geometry.instanceCount = 0;
  }

  private rebind(): void {
    this.buffer = new InstancedInterleavedBuffer(this.table.data, this.table.stride);
    this.buffer.setUsage(DynamicDrawUsage);
    let offset = 0;
    for (const [name, size] of this.layout) {
      this.geometry.setAttribute(name, new InterleavedBufferAttribute(this.buffer, size, offset));
      offset += size;
    }
    forgetInstanceLimit(this.geometry);
    this.generation = this.table.generation;
  }

  /** Call after `table.sync`. */
  upload(): void {
    const { table } = this;
    if (this.generation !== table.generation) {
      this.rebind();
    } else if (table.dirty.length > 0) {
      for (let i = 0; i < table.dirty.length; i += 2) {
        const start = table.dirty[i]!;
        this.buffer.addUpdateRange(start * table.stride, (table.dirty[i + 1]! - start) * table.stride);
      }
      this.buffer.needsUpdate = true;
    }
    this.geometry.instanceCount = table.count;
  }

  /** Marks the whole buffer for upload (after writing into table.data directly). */
  uploadAll(): void {
    if (this.generation !== this.table.generation) this.rebind();
    this.buffer.clearUpdateRanges();
    this.buffer.needsUpdate = true;
    this.geometry.instanceCount = this.table.count;
  }

  dispose(): void {
    this.geometry.dispose();
  }
}

function quadGeometry(): BufferGeometry {
  const geometry = new BufferGeometry();
  geometry.setAttribute("position", new BufferAttribute(new Float32Array([-1, -1, 0, 1, -1, 0, 1, 1, 0, -1, 1, 0]), 3));
  geometry.setIndex([0, 1, 2, 0, 2, 3]);
  return geometry;
}

function segmentGeometry(): BufferGeometry {
  const geometry = new BufferGeometry();
  geometry.setAttribute("position", new BufferAttribute(new Float32Array([0, -1, 0, 1, -1, 0, 1, 1, 0, 0, 1, 0]), 3));
  geometry.setIndex([0, 1, 2, 0, 2, 3]);
  return geometry;
}

// ---------------------------------------------------------------------------
// Earth and atmosphere
// ---------------------------------------------------------------------------

/** Numbers that shape the look of the earth. Tuned by eye against the design concept, see docs/design/globe.md. */
export interface EarthLook {
  /** 0 gray, 1 the colors of the imagery. */
  saturation: number;
  landGamma: number;
  landGain: number;
  /** How far land is pulled toward the cold tint. */
  tintAmount: number;
  /** Brightness of the ground on the night side, relative to the day side. */
  nightFloor: number;
  /** Brightness of the uniformly lit "data" look (terminator off). */
  flatLight: number;
  cityLights: number;
  specular: number;
  relief: number;
  /** Atmosphere veil on the disc near the limb. */
  rim: number;
  /** Atmosphere outside the limb. */
  halo: number;
  /** Scale height of the halo in earth radii. */
  haloScale: number;
}

export const DEFAULT_LOOK: EarthLook = {
  saturation: 0.34,
  landGamma: 1.25,
  landGain: 0.62,
  tintAmount: 0.3,
  nightFloor: 0.46,
  flatLight: 0.72,
  cityLights: 0.85,
  specular: 0.11,
  relief: 2.4,
  rim: 0.3,
  halo: 0.5,
  haloScale: 0.013,
};

const SHELL = 0.085;

function earthGeometry(segments: number): BufferGeometry {
  const rows = Math.max(8, Math.round(segments / 2));
  const positions = new Float32Array((segments + 1) * (rows + 1) * 3);
  const uvs = new Float32Array((segments + 1) * (rows + 1) * 2);
  const indices: number[] = [];
  let p = 0;
  let t = 0;
  for (let row = 0; row <= rows; row++) {
    const lat = 90 - (row / rows) * 180;
    for (let column = 0; column <= segments; column++) {
      const lon = -180 + (column / segments) * 360;
      latLonToVec3(lat, lon, positions, p);
      p += 3;
      uvs[t++] = column / segments;
      uvs[t++] = 1 - row / rows;
    }
  }
  for (let row = 0; row < rows; row++) {
    for (let column = 0; column < segments; column++) {
      const a = row * (segments + 1) + column;
      const b = a + segments + 1;
      // Counter-clockwise seen from outside.
      indices.push(a, b, a + 1, b, b + 1, a + 1);
    }
  }
  const geometry = new BufferGeometry();
  geometry.setAttribute("position", new BufferAttribute(positions, 3));
  geometry.setAttribute("uv", new BufferAttribute(uvs, 2));
  geometry.setIndex(indices);
  return geometry;
}

export class EarthLayer {
  readonly mesh: Mesh<BufferGeometry, ShaderMaterial>;
  readonly halo: Mesh<BufferGeometry, ShaderMaterial>;
  readonly sunDir = new Vector3(1, 0, 0);
  private readonly uniforms: Record<string, IUniform>;
  private readonly haloUniforms: Record<string, IUniform>;

  constructor(segments: number, options: { relief: boolean; specular: boolean }) {
    const dayNight = { value: 1 };
    const sun = { value: this.sunDir };
    const atmosphere = { value: new Vector3() };
    this.uniforms = {
      uDay: { value: null },
      uNight: { value: null },
      uAux: { value: null },
      uAuxTexel: { value: new Vector2(1 / 2048, 1 / 1024) },
      uTextured: { value: 0 },
      uDayNight: dayNight,
      uSunDir: sun,
      uOceanDeep: { value: new Vector3() },
      uOceanShallow: { value: new Vector3() },
      uLandTint: { value: new Vector3() },
      uLightColor: { value: new Vector3() },
      uAtmosphere: atmosphere,
      uPlaceholder: { value: new Vector3() },
      uSaturation: { value: 0 },
      uLandGamma: { value: 1 },
      uLandGain: { value: 1 },
      uTintAmount: { value: 0 },
      uNightFloor: { value: 0 },
      uFlatLight: { value: 1 },
      uLights: { value: 0 },
      uSpecular: { value: 0 },
      uRelief: { value: 0 },
      uRim: { value: 0 },
    };
    const earthMaterial = material(glsl.earthVertex, glsl.earthFragment, this.uniforms, { depthTest: true, depthWrite: true });
    earthMaterial.defines = {};
    if (options.relief) earthMaterial.defines["USE_RELIEF"] = "";
    if (options.specular) earthMaterial.defines["USE_SPECULAR"] = "";
    this.mesh = new Mesh(earthGeometry(segments), earthMaterial);
    this.mesh.frustumCulled = false;
    this.mesh.renderOrder = 1;

    this.haloUniforms = {
      uAtmosphere: atmosphere,
      uSunDir: sun,
      uDayNight: dayNight,
      uStrength: { value: 0 },
      uScaleHeight: { value: 0.013 },
      uShell: { value: SHELL },
    };
    this.halo = new Mesh(new SphereGeometry(1 + SHELL, 96, 48), material(glsl.atmosphereVertex, glsl.atmosphereFragment, this.haloUniforms, { side: BackSide }));
    this.halo.frustumCulled = false;
    this.halo.renderOrder = 0;
    this.setLook(DEFAULT_LOOK);
  }

  setTheme(theme: GlobeTheme): void {
    const u = this.uniforms;
    setVec3(u["uOceanDeep"]!.value as Vector3, mixColor(theme.space, theme.bg, 0.7));
    setVec3(u["uOceanShallow"]!.value as Vector3, mixColor(theme.surface, theme.surface3, 0.75));
    setVec3(u["uLandTint"]!.value as Vector3, theme.text3);
    // City lights are a pale warm white: clearly not the amber that means "degraded".
    setVec3(u["uLightColor"]!.value as Vector3, mixColor(theme.text, theme.warn, 0.3));
    setVec3(u["uAtmosphere"]!.value as Vector3, theme.atmosphere);
    setVec3(u["uPlaceholder"]!.value as Vector3, mixColor(theme.bg, theme.surface, 0.6));
  }

  setLook(look: EarthLook): void {
    const u = this.uniforms;
    u["uSaturation"]!.value = look.saturation;
    u["uLandGamma"]!.value = look.landGamma;
    u["uLandGain"]!.value = look.landGain;
    u["uTintAmount"]!.value = look.tintAmount;
    u["uNightFloor"]!.value = look.nightFloor;
    u["uFlatLight"]!.value = look.flatLight;
    u["uLights"]!.value = look.cityLights;
    u["uSpecular"]!.value = look.specular;
    u["uRelief"]!.value = look.relief;
    u["uRim"]!.value = look.rim;
    this.haloUniforms["uStrength"]!.value = look.halo;
    this.haloUniforms["uScaleHeight"]!.value = look.haloScale;
  }

  setTextures(day: Texture, night: Texture, aux: Texture): void {
    this.uniforms["uDay"]!.value = day;
    this.uniforms["uNight"]!.value = night;
    this.setAux(aux);
  }

  setTexture(slot: "uDay" | "uNight" | "uAux", texture: Texture): Texture | null {
    const previous = this.uniforms[slot]!.value as Texture | null;
    if (slot === "uAux") this.setAux(texture);
    else this.uniforms[slot]!.value = texture;
    return previous;
  }

  private setAux(aux: Texture): void {
    this.uniforms["uAux"]!.value = aux;
    const image = aux.image as { width?: number; height?: number } | null;
    (this.uniforms["uAuxTexel"]!.value as Vector2).set(1 / (image?.width ?? 2048), 1 / (image?.height ?? 1024));
  }

  get textured(): number {
    return this.uniforms["uTextured"]!.value as number;
  }

  set textured(value: number) {
    this.uniforms["uTextured"]!.value = value;
  }

  get dayNight(): number {
    return this.uniforms["uDayNight"]!.value as number;
  }

  set dayNight(value: number) {
    this.uniforms["uDayNight"]!.value = value;
  }

  textures(): Texture[] {
    return (["uDay", "uNight", "uAux"] as const).map((slot) => this.uniforms[slot]!.value as Texture | null).filter((t): t is Texture => t !== null);
  }

  dispose(): void {
    for (const texture of this.textures()) texture.dispose();
    this.mesh.geometry.dispose();
    this.mesh.material.dispose();
    this.halo.geometry.dispose();
    this.halo.material.dispose();
  }
}

// ---------------------------------------------------------------------------
// Lines
// ---------------------------------------------------------------------------

export class LineLayer {
  readonly mesh: Mesh<InstancedBufferGeometry, ShaderMaterial>;
  private readonly color = new Vector4(1, 1, 1, 1);
  private readonly uniforms: Record<string, IUniform>;
  private static base: BufferGeometry | null = null;
  private enabled = true;

  constructor(shared: SharedUniforms, width: number, renderOrder: number, fadeWithData = false) {
    this.uniforms = {
      uViewport: shared.uViewport,
      uPixelRatio: shared.uPixelRatio,
      uLimbFade: shared.uLimbFade,
      uColor: { value: this.color },
      uWidth: { value: width },
      uOpacity: fadeWithData ? shared.uOpacity : { value: 1 },
    };
    const geometry = new InstancedBufferGeometry();
    const base = (LineLayer.base ??= segmentGeometry());
    geometry.index = base.index;
    geometry.setAttribute("position", base.attributes["position"]!);
    geometry.instanceCount = 0;
    this.mesh = new Mesh(geometry, material(glsl.lineVertex, glsl.lineFragment, this.uniforms));
    this.mesh.frustumCulled = false;
    this.mesh.renderOrder = renderOrder;
    this.mesh.visible = false;
  }

  /** @param segments 6 floats per segment: start xyz, end xyz */
  setSegments(segments: Float32Array): void {
    const geometry = this.mesh.geometry;
    const buffer = new InstancedInterleavedBuffer(segments, 6);
    geometry.setAttribute("iStart", new InterleavedBufferAttribute(buffer, 3, 0));
    geometry.setAttribute("iEnd", new InterleavedBufferAttribute(buffer, 3, 3));
    forgetInstanceLimit(geometry);
    geometry.instanceCount = segments.length / 6;
    this.mesh.visible = this.enabled && segments.length > 0;
  }

  /** Switches the layer off without dropping its geometry (level of detail). */
  set shown(value: boolean) {
    this.enabled = value;
    this.mesh.visible = value && this.mesh.geometry.instanceCount > 0;
  }

  get shown(): boolean {
    return this.enabled;
  }

  setColor(color: Rgba, alphaScale = 1): void {
    this.color.set(color[0], color[1], color[2], color[3] * alphaScale);
  }

  set width(value: number) {
    this.uniforms["uWidth"]!.value = value;
  }

  get segmentCount(): number {
    return this.mesh.geometry.instanceCount;
  }

  dispose(): void {
    this.mesh.geometry.dispose();
    this.mesh.material.dispose();
  }
}

// ---------------------------------------------------------------------------
// Country fills
// ---------------------------------------------------------------------------

const FILL_DATA_WIDTH = 512;

export interface CountryPaint {
  color: Rgba | null;
  hatch: boolean;
}

export class FillLayer {
  readonly mesh: Mesh<BufferGeometry, ShaderMaterial>;
  private readonly data = new Uint8Array(FILL_DATA_WIDTH * 2 * 4);
  private readonly texture: DataTexture;
  private readonly uniforms: Record<string, IUniform>;
  private highlighted: number[] = [];

  constructor(shared: SharedUniforms) {
    this.texture = new DataTexture(this.data, FILL_DATA_WIDTH, 2, RGBAFormat, UnsignedByteType);
    this.texture.magFilter = NearestFilter;
    this.texture.minFilter = NearestFilter;
    this.texture.wrapS = ClampToEdgeWrapping;
    this.texture.wrapT = ClampToEdgeWrapping;
    this.texture.needsUpdate = true;
    this.uniforms = {
      uData: { value: this.texture },
      uDataWidth: { value: FILL_DATA_WIDTH },
      uOpacity: { value: 1 },
      uLimbFade: shared.uLimbFade,
      uHatchColor: { value: new Vector3() },
      uHatchGround: { value: new Vector3() },
      uHighlight: { value: new Vector3() },
    };
    this.mesh = new Mesh(new BufferGeometry(), material(glsl.fillVertex, glsl.fillFragment, this.uniforms, { side: DoubleSide }));
    this.mesh.frustumCulled = false;
    this.mesh.renderOrder = 2;
    this.mesh.visible = false;
  }

  get ready(): boolean {
    return this.mesh.geometry.getAttribute("position") !== undefined;
  }

  setGeometry(positions: Float32Array, countries: Float32Array): void {
    const geometry = new BufferGeometry();
    geometry.setAttribute("position", new BufferAttribute(positions, 3));
    geometry.setAttribute("aCountry", new BufferAttribute(countries, 1));
    this.mesh.geometry.dispose();
    this.mesh.geometry = geometry;
    this.mesh.visible = true;
  }

  setTheme(theme: GlobeTheme): void {
    setVec3(this.uniforms["uHatchColor"]!.value as Vector3, theme.text3);
    setVec3(this.uniforms["uHatchGround"]!.value as Vector3, theme.noData);
    setVec3(this.uniforms["uHighlight"]!.value as Vector3, theme.text);
  }

  /** Paints all countries. `paint` is asked for every country index below `count`. */
  setPaint(count: number, paint: (index: number) => CountryPaint | null, alpha: number): void {
    const data = this.data;
    const n = Math.min(count, FILL_DATA_WIDTH);
    for (let index = 0; index < n; index++) {
      const o = index * 4;
      const flags = (FILL_DATA_WIDTH + index) * 4;
      const entry = paint(index);
      if (entry?.color) {
        data[o] = Math.round(entry.color[0] * 255);
        data[o + 1] = Math.round(entry.color[1] * 255);
        data[o + 2] = Math.round(entry.color[2] * 255);
        data[o + 3] = Math.round(entry.color[3] * alpha * 255);
      } else {
        data[o] = data[o + 1] = data[o + 2] = data[o + 3] = 0;
      }
      data[flags] = entry?.hatch ? 255 : 0;
    }
    this.texture.needsUpdate = true;
  }

  /** Hover and selection. Strength 1 for selected, about 0.5 for hovered. */
  setHighlights(entries: readonly (readonly [index: number, strength: number])[]): void {
    for (const index of this.highlighted) this.data[(FILL_DATA_WIDTH + index) * 4 + 1] = 0;
    this.highlighted = [];
    for (const [index, strength] of entries) {
      if (index < 0 || index >= FILL_DATA_WIDTH) continue;
      const o = (FILL_DATA_WIDTH + index) * 4 + 1;
      this.data[o] = Math.max(this.data[o]!, Math.round(strength * 255));
      this.highlighted.push(index);
    }
    this.texture.needsUpdate = true;
  }

  dispose(): void {
    this.texture.dispose();
    this.mesh.geometry.dispose();
    this.mesh.material.dispose();
  }
}

// ---------------------------------------------------------------------------
// Marks
// ---------------------------------------------------------------------------

const MARK_LAYOUT: Layout = [
  ["iPos", 3],
  ["iSize", 1],
  ["iColor", 4],
  ["iParams", 4],
];

export class MarkLayer {
  readonly mesh: Mesh<InstancedBufferGeometry, ShaderMaterial>;
  readonly table = new InstanceTable(12, 1024);
  private readonly binding: InstanceBinding;
  private readonly uniforms: Record<string, IUniform>;
  private readonly base = quadGeometry();

  constructor(shared: SharedUniforms) {
    this.uniforms = {
      uPxWorld: shared.uPxWorld,
      uScale: shared.uScale,
      uLimbFade: shared.uLimbFade,
      uOpacity: shared.uOpacity,
      uHalo: { value: new Vector3() },
      uEmphasis: { value: new Vector3() },
    };
    this.binding = new InstanceBinding(this.base, this.table, MARK_LAYOUT);
    this.mesh = new Mesh(this.binding.geometry, material(glsl.markVertex, glsl.markFragment, this.uniforms));
    this.mesh.frustumCulled = false;
    this.mesh.renderOrder = 7;
  }

  setTheme(theme: GlobeTheme): void {
    setVec3(this.uniforms["uHalo"]!.value as Vector3, theme.space);
    setVec3(this.uniforms["uEmphasis"]!.value as Vector3, theme.text);
  }

  /** Diffs the marks into the instance buffer. Returns the number of instances that changed. */
  sync(marks: readonly SceneMark[], theme: GlobeTheme, hovered: string | null, selected: string | null): number {
    const changed = this.table.sync(
      marks,
      (mark) => mark.key,
      (mark, out) => {
        const color = markColor(theme, mark);
        const key = entityKey(mark.ref);
        out[0] = mark.x;
        out[1] = mark.y;
        out[2] = mark.z;
        out[3] = mark.radius;
        out[4] = color[0];
        out[5] = color[1];
        out[6] = color[2];
        out[7] = color[3] * mark.opacity;
        out[8] = mark.shape;
        out[9] = mark.hollow ? 1 : 0;
        out[10] = key === selected ? 2 : key === hovered ? 1 : 0;
        out[11] = 0;
      },
    );
    this.binding.upload();
    this.mesh.visible = this.table.count > 0;
    return changed;
  }

  dispose(): void {
    this.binding.dispose();
    this.base.dispose();
    this.mesh.material.dispose();
  }
}

// ---------------------------------------------------------------------------
// Pulses
// ---------------------------------------------------------------------------

const PULSE_CAPACITY = 256;

export class PulseLayer {
  readonly mesh: Mesh<InstancedBufferGeometry, ShaderMaterial>;
  /** Seconds one pulse lasts. Matches --np-dur-pulse. */
  duration = 1.6;
  private readonly table = new InstanceTable(8, PULSE_CAPACITY);
  private readonly binding: InstanceBinding;
  private readonly base = quadGeometry();
  private next = 0;
  private lastEnd = -Infinity;
  private readonly uniforms: Record<string, IUniform>;

  constructor(shared: SharedUniforms) {
    // All slots exist from the start; a slot with a start time in the far
    // past draws nothing.
    this.table.count = PULSE_CAPACITY;
    for (let i = 0; i < PULSE_CAPACITY; i++) this.table.data[i * 8 + 7] = -1e6;
    this.uniforms = {
      uPxWorld: shared.uPxWorld,
      uScale: shared.uScale,
      uLimbFade: shared.uLimbFade,
      uTime: shared.uTime,
      uDuration: { value: this.duration },
    };
    this.binding = new InstanceBinding(this.base, this.table, [
      ["iPos", 3],
      ["iSize", 1],
      ["iColor", 4],
    ]);
    this.binding.uploadAll();
    this.mesh = new Mesh(this.binding.geometry, material(glsl.pulseVertex, glsl.pulseFragment, this.uniforms));
    this.mesh.frustumCulled = false;
    this.mesh.renderOrder = 6;
    this.mesh.visible = false;
  }

  add(x: number, y: number, z: number, radius: number, color: Rgba, timeSec: number): void {
    const o = this.next * 8;
    const data = this.table.data;
    data[o] = x;
    data[o + 1] = y;
    data[o + 2] = z;
    data[o + 3] = radius;
    data[o + 4] = color[0];
    data[o + 5] = color[1];
    data[o + 6] = color[2];
    data[o + 7] = timeSec;
    this.next = (this.next + 1) % PULSE_CAPACITY;
    this.lastEnd = timeSec + this.duration;
    this.uniforms["uDuration"]!.value = this.duration;
    this.binding.uploadAll();
    this.mesh.visible = true;
  }

  /** Whether a pulse is still running at this time. Hides the mesh when none is. */
  active(timeSec: number): boolean {
    const running = timeSec < this.lastEnd;
    if (!running) this.mesh.visible = false;
    return running;
  }

  dispose(): void {
    this.binding.dispose();
    this.base.dispose();
    this.mesh.material.dispose();
  }
}

// ---------------------------------------------------------------------------
// Incident areas
// ---------------------------------------------------------------------------

const CAP_SEGMENTS = 96;
const CAP_RINGS = [0, 0.4, 0.75, 0.93, 1, 2];

function capGeometry(): BufferGeometry {
  const positions: number[] = [];
  const indices: number[] = [];
  for (const r of CAP_RINGS) {
    for (let s = 0; s <= CAP_SEGMENTS; s++) positions.push(r, (s / CAP_SEGMENTS) * Math.PI * 2, 0);
  }
  const row = CAP_SEGMENTS + 1;
  for (let ring = 0; ring + 1 < CAP_RINGS.length; ring++) {
    for (let s = 0; s < CAP_SEGMENTS; s++) {
      const a = ring * row + s;
      const b = a + row;
      indices.push(a, b, a + 1, b, b + 1, a + 1);
    }
  }
  const geometry = new BufferGeometry();
  geometry.setAttribute("position", new BufferAttribute(new Float32Array(positions), 3));
  geometry.setIndex(indices);
  return geometry;
}

export class RingLayer {
  readonly mesh: Mesh<InstancedBufferGeometry, ShaderMaterial>;
  readonly table = new InstanceTable(12, 64);
  private readonly binding: InstanceBinding;
  private readonly base = capGeometry();
  /** True when at least one ring is animated. */
  animated = false;

  constructor(shared: SharedUniforms) {
    const uniforms: Record<string, IUniform> = {
      uPxWorld: shared.uPxWorld,
      uTime: shared.uTime,
      uMotion: shared.uMotion,
      uPixelRatio: shared.uPixelRatio,
      uOpacity: shared.uOpacity,
      uLimbFade: shared.uLimbFade,
      uPeriod: { value: 3.6 },
    };
    this.binding = new InstanceBinding(this.base, this.table, [
      ["iCenter", 3],
      ["iRadius", 1],
      ["iColor", 4],
      ["iParams", 4],
    ]);
    this.mesh = new Mesh(this.binding.geometry, material(glsl.capVertex, glsl.capFragment, uniforms, { side: DoubleSide }));
    this.mesh.frustumCulled = false;
    this.mesh.renderOrder = 5;
  }

  sync(rings: readonly SceneRing[], theme: GlobeTheme, hovered: string | null, selected: string | null): void {
    let animated = false;
    this.table.sync(
      rings,
      (ring) => ring.key,
      (ring, out, index) => {
        const color = theme.severity[ring.severity];
        const key = entityKey(ring.ref);
        if (ring.confirmed) animated = true;
        out[0] = ring.x;
        out[1] = ring.y;
        out[2] = ring.z;
        out[3] = Math.min(1.3, ring.radiusKm / EARTH_RADIUS_KM);
        out[4] = color[0];
        out[5] = color[1];
        out[6] = color[2];
        out[7] = color[3];
        out[8] = ring.confirmed ? 1 : 0;
        out[9] = key === selected ? 1 : key === hovered ? 0.5 : 0;
        // Spread the phases so that several incidents do not pulse in step.
        out[10] = (index * 0.381966) % 1;
        out[11] = 0;
      },
    );
    this.animated = animated;
    this.binding.upload();
    this.mesh.visible = this.table.count > 0;
  }

  dispose(): void {
    this.binding.dispose();
    this.base.dispose();
    this.mesh.material.dispose();
  }
}

// ---------------------------------------------------------------------------
// Arcs
// ---------------------------------------------------------------------------

function arcGeometry(segments: number): BufferGeometry {
  const positions = new Float32Array((segments + 1) * 2 * 3);
  const indices: number[] = [];
  for (let i = 0; i <= segments; i++) {
    const t = i / segments;
    positions.set([t, -1, 0, t, 1, 0], i * 6);
    if (i < segments) {
      const a = i * 2;
      indices.push(a, a + 2, a + 1, a + 1, a + 2, a + 3);
    }
  }
  const geometry = new BufferGeometry();
  geometry.setAttribute("position", new BufferAttribute(positions, 3));
  geometry.setIndex(indices);
  return geometry;
}

export class ArcLayer {
  readonly mesh: Mesh<InstancedBufferGeometry, ShaderMaterial>;
  readonly table = new InstanceTable(14, 128);
  private readonly binding: InstanceBinding;
  private readonly base: BufferGeometry;
  private readonly scratch = [0, 0, 0];

  constructor(shared: SharedUniforms, segments: number) {
    this.base = arcGeometry(segments);
    const uniforms: Record<string, IUniform> = {
      uViewport: shared.uViewport,
      uPixelRatio: shared.uPixelRatio,
      uPxWorld: shared.uPxWorld,
      uTime: shared.uTime,
      uMotion: shared.uMotion,
      uOpacity: shared.uOpacity,
      uWidth: { value: 1.15 },
      uSegments: { value: segments },
    };
    this.binding = new InstanceBinding(this.base, this.table, [
      ["iFrom", 3],
      ["iTo", 3],
      ["iColor", 4],
      ["iParams", 4],
    ]);
    // Arcs rise above the surface, so the globe has to hide the part behind it.
    this.mesh = new Mesh(this.binding.geometry, material(glsl.arcVertex, glsl.arcFragment, uniforms, { depthTest: true, side: DoubleSide }));
    this.mesh.frustumCulled = false;
    this.mesh.renderOrder = 8;
  }

  sync(arcs: readonly SceneArc[], limit: number, theme: GlobeTheme, hovered: string | null, selected: string | null): void {
    const drawn = arcs.length > limit ? arcs.slice(0, limit) : arcs;
    const v = this.scratch;
    this.table.sync(
      drawn,
      (arc) => arc.key,
      (arc, out) => {
        const color = stateColor(theme, arc.state, "link");
        const key = entityKey(arc.ref);
        latLonToVec3(arc.fromLat, arc.fromLon, v);
        out[0] = v[0]!;
        out[1] = v[1]!;
        out[2] = v[2]!;
        latLonToVec3(arc.toLat, arc.toLon, v);
        out[3] = v[0]!;
        out[4] = v[1]!;
        out[5] = v[2]!;
        out[6] = color[0];
        out[7] = color[1];
        out[8] = color[2];
        out[9] = arc.estimate ? 0.62 : 0.78;
        out[10] = Math.min(arc.angle, Math.PI - 0.01);
        out[11] = arcHeight(arc.angle);
        out[12] = arc.estimate ? 1 : 0;
        out[13] = key === selected ? 2 : key === hovered ? 1 : 0;
      },
    );
    this.binding.upload();
    this.mesh.visible = this.table.count > 0;
  }

  dispose(): void {
    this.binding.dispose();
    this.base.dispose();
    this.mesh.material.dispose();
  }
}

export function refKey(ref: EntityRef | null | undefined): string | null {
  return ref ? entityKey(ref) : null;
}

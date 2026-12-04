import { afterEach, describe, expect, it } from "vitest";
import { AUTO_ROTATE_RESUME_MS, OrbitState } from "../src/core/orbit";
import { pickScene } from "../src/core/picking";
import { FALLBACK_THEME } from "../src/core/theme";
import { GlobeEngine, type RendererLike } from "../src/three/GlobeEngine";
import { DEFAULT_LAYERS, type GlobeLayers } from "../src/types";
import { cell, sampleData } from "./helpers";

/** A renderer that draws nothing and a frame scheduler the test advances by hand. */
function createHarness(view = { lat: 50, lon: 8, altitude: 0.4 }) {
  let frames = 0;
  let now = 1000;
  let nextId = 1;
  const queue = new Map<number, (now: number) => void>();
  const renderer: RendererLike = {
    render: () => void frames++,
    setSize: () => undefined,
    setPixelRatio: () => undefined,
    setClearColor: () => undefined,
    dispose: () => undefined,
    info: { render: { calls: 0, triangles: 0 } },
    capabilities: { maxTextureSize: 8192, getMaxAnisotropy: () => 8 },
    getContext: () => null,
  };
  const listeners = new Map<string, () => void>();
  const canvas = {
    addEventListener: (type: string, listener: () => void) => void listeners.set(type, listener),
    removeEventListener: (type: string) => void listeners.delete(type),
  } as unknown as HTMLCanvasElement;
  const engine = new GlobeEngine({
    canvas,
    assetBaseUrl: "/globe",
    quality: "high",
    theme: FALLBACK_THEME,
    initialView: view,
    createRenderer: () => renderer,
    scheduler: {
      request(callback) {
        const id = nextId++;
        queue.set(id, callback);
        return id;
      },
      cancel: (id) => void queue.delete(id),
    },
    skipAssets: true,
  });
  engine.setSize(1440, 900, 1);
  /** Runs one pending frame, `stepMs` later. Returns false when none was pending. */
  const step = (stepMs = 16): boolean => {
    const entry = queue.entries().next();
    if (entry.done) return false;
    const [id, callback] = entry.value;
    queue.delete(id);
    now += stepMs;
    callback(now);
    return true;
  };
  /** Runs frames until the engine stops asking for them. Returns how many ran. */
  const settle = (limit = 500): number => {
    let ran = 0;
    while (ran < limit && step()) ran++;
    return ran;
  };
  return { engine, step, settle, pending: () => queue.size, frames: () => frames, listeners };
}

const layers = (patch: Partial<GlobeLayers>): GlobeLayers => ({ ...DEFAULT_LAYERS, ...patch });
const engines: GlobeEngine[] = [];
function harness(view?: { lat: number; lon: number; altitude: number }) {
  const created = createHarness(view);
  engines.push(created.engine);
  return created;
}
afterEach(() => {
  for (const engine of engines.splice(0)) engine.dispose();
});

describe("layers through the engine", () => {
  it("fills and empties the instance buffers as layers are toggled", () => {
    const { engine } = harness();
    const data = sampleData();
    engine.setData(data, layers({ facilities: true, targets: true }), undefined);
    const { marks, rings, arcs } = engine.objects;
    // 4 cells, 1 anchor, 2 facilities, 1 target, 1 incident marker.
    expect(marks.table.count).toBe(9);
    expect(rings.table.count).toBe(1);
    expect(arcs.table.count).toBe(2);
    expect(arcs.mesh.visible).toBe(true);

    engine.setData(data, layers({ facilities: true, targets: true, nodes: false }), undefined);
    expect(marks.table.count).toBe(5);
    expect(marks.table.slotOf("cell:c1")).toBe(-1);
    expect(marks.table.slotOf("point:a1")).toBeGreaterThanOrEqual(0);

    engine.setData(data, layers({ nodes: false, anchors: false, incidents: false, links: false }), undefined);
    expect(marks.table.count).toBe(0);
    expect(marks.mesh.visible).toBe(false);
    expect(rings.table.count).toBe(0);
    expect(rings.mesh.visible).toBe(false);
    expect(arcs.table.count).toBe(0);
    expect(arcs.mesh.visible).toBe(false);
  });

  it("uploads only the instance that changed", () => {
    const { engine } = harness();
    const data = sampleData();
    engine.setData(data, DEFAULT_LAYERS, undefined);
    const table = engine.objects.marks.table;
    const slot = table.slotOf("cell:c2");
    const changed = { ...data, cells: data.cells.map((item) => (item.id === "c2" ? { ...item, state: "outage" as const } : item)) };
    engine.setData(changed, DEFAULT_LAYERS, undefined);
    expect(table.dirty).toEqual([slot, slot + 1]);
    engine.setData(changed, DEFAULT_LAYERS, undefined);
    expect(table.dirty).toEqual([]);
  });

  it("switches the terminator with the day and night layer", () => {
    const { engine, settle } = harness();
    engine.setReducedMotion(true);
    engine.setData(sampleData(), layers({ daynight: false }), undefined);
    settle();
    expect(engine.objects.earth.dayNight).toBe(0);
    engine.setData(sampleData(), layers({ daynight: true }), undefined);
    settle();
    expect(engine.objects.earth.dayNight).toBe(1);
  });

  it("clusters from far away and shows single cells up close", () => {
    const far = harness({ lat: 50, lon: 8, altitude: 2.4 });
    far.engine.setData(sampleData(), DEFAULT_LAYERS, undefined);
    expect(far.engine.scene.marks.some((mark) => mark.ref.type === "cluster")).toBe(true);
    const near = harness({ lat: 50, lon: 8, altitude: 0.4 });
    near.engine.setData(sampleData(), DEFAULT_LAYERS, undefined);
    expect(near.engine.scene.marks.some((mark) => mark.ref.type === "cluster")).toBe(false);
  });
});

describe("rendering on demand", () => {
  it("stops drawing when nothing changes", () => {
    const { engine, settle, pending, frames } = harness();
    engine.setReducedMotion(true);
    engine.setData(sampleData(), DEFAULT_LAYERS, undefined);
    expect(settle()).toBeLessThan(20);
    expect(pending()).toBe(0);
    const drawn = frames();
    expect(drawn).toBeGreaterThan(0);

    engine.nudge(1, 0);
    expect(pending()).toBe(1);
    settle();
    expect(frames()).toBe(drawn + 1);
    expect(pending()).toBe(0);
  });

  it("draws nothing while hidden and catches up afterwards", () => {
    const { engine, settle, pending, frames } = harness();
    engine.setReducedMotion(true);
    engine.setData(sampleData(), DEFAULT_LAYERS, undefined);
    settle();
    const drawn = frames();
    engine.setVisible(false);
    engine.nudge(1, 0);
    engine.setData(sampleData(), layers({ links: false }), undefined);
    expect(pending()).toBe(0);
    expect(frames()).toBe(drawn);
    engine.setVisible(true);
    settle();
    expect(frames()).toBeGreaterThan(drawn);
  });

  it("stops after the context is lost and resumes when it is restored", () => {
    const { engine, settle, pending, frames, listeners } = harness();
    engine.setReducedMotion(true);
    engine.setData(sampleData(), DEFAULT_LAYERS, undefined);
    settle();
    const drawn = frames();
    listeners.get("webglcontextlost")!();
    engine.nudge(1, 0);
    expect(pending()).toBe(0);
    listeners.get("webglcontextrestored")!();
    settle();
    expect(frames()).toBeGreaterThan(drawn);
  });
});

describe("reduced motion", () => {
  it("keeps animating links and confirmed incidents only when motion is allowed", () => {
    const moving = harness();
    moving.engine.setData(sampleData(), DEFAULT_LAYERS, undefined);
    for (let i = 0; i < 80; i++) moving.step();
    // The ambient animation keeps asking for frames.
    expect(moving.pending()).toBe(1);

    const still = harness();
    still.engine.setReducedMotion(true);
    still.engine.setData(sampleData(), DEFAULT_LAYERS, undefined);
    still.settle();
    expect(still.pending()).toBe(0);
  });

  it("does not pulse", () => {
    const moving = harness();
    moving.engine.setData({ cells: [cell("c1", 50, 8, 3)] }, DEFAULT_LAYERS, undefined);
    moving.settle(30);
    moving.engine.pulse([{ cell_id: "c1" }]);
    expect(moving.engine.objects.pulses.mesh.visible).toBe(true);

    const still = harness();
    still.engine.setReducedMotion(true);
    still.engine.setData({ cells: [cell("c1", 50, 8, 3)] }, DEFAULT_LAYERS, undefined);
    still.settle();
    still.engine.pulse([{ cell_id: "c1" }]);
    expect(still.engine.objects.pulses.mesh.visible).toBe(false);
    expect(still.pending()).toBe(0);
  });

  it("pulses a cell once, not on every event, and only on the near side", () => {
    const { engine, settle } = harness();
    engine.setData({ cells: [cell("near", 50, 8, 3), cell("far", -50, -172, 3)] }, DEFAULT_LAYERS, undefined);
    settle(30);
    const slots = (): number => {
      const data = engine.objects.pulses["table" as keyof typeof engine.objects.pulses] as unknown as { data: Float32Array };
      let active = 0;
      for (let i = 7; i < data.data.length; i += 8) if (data.data[i]! > -1e5) active++;
      return active;
    };
    engine.pulse([{ cell_id: "near" }, { cell_id: "near" }, { cell_id: "far" }, { cell_id: "missing" }]);
    engine.pulse([{ cell_id: "near" }]);
    expect(slots()).toBe(1);
  });

  it("jumps instead of flying, and does not rotate by itself", () => {
    const orbit = new OrbitState({ lat: 0, lon: 0, altitude: 2 });
    orbit.reducedMotion = true;
    orbit.autoRotate = true;
    orbit.flyTo({ lat: 40, lon: 100, altitude: 1 }, 0);
    expect(orbit.view).toEqual({ lat: 40, lon: 100, altitude: 1 });
    expect(orbit.isFlying).toBe(false);
    orbit.zoomBy(0.5, 0);
    expect(orbit.altitude).toBe(0.5);
    expect(orbit.update(0.016, AUTO_ROTATE_RESUME_MS * 3)).toBe(false);
    expect(orbit.autoRotateResumeIn(0)).toBeNull();
    expect(orbit.lon).toBe(100);
  });
});

describe("camera", () => {
  it("rotates when idle, pauses on interaction and resumes after the delay", () => {
    const orbit = new OrbitState({ lat: 0, lon: 0, altitude: 2 });
    orbit.autoRotate = true;
    orbit.interact(0);
    expect(orbit.update(0.016, 1000)).toBe(false);
    expect(orbit.autoRotateResumeIn(1000)).toBe(AUTO_ROTATE_RESUME_MS - 1000);
    expect(orbit.update(0.016, AUTO_ROTATE_RESUME_MS + 1)).toBe(true);
    expect(orbit.lon).toBeGreaterThan(0);
    const lon = orbit.lon;
    orbit.nudge(0, 0, AUTO_ROTATE_RESUME_MS + 100);
    expect(orbit.update(0.016, AUTO_ROTATE_RESUME_MS + 200)).toBe(false);
    expect(orbit.lon).toBe(lon);
  });

  it("never tilts over a pole and respects the zoom limits", () => {
    const orbit = new OrbitState({ lat: 80, lon: 0, altitude: 2 });
    orbit.beginDrag(0);
    orbit.drag(0, 30, 0.016, 16);
    expect(orbit.lat).toBe(orbit.limits.maxLat);
    orbit.drag(0, -400, 0.016, 32);
    expect(orbit.lat).toBe(-orbit.limits.maxLat);
    orbit.reducedMotion = true;
    orbit.zoomBy(1e-6, 0);
    expect(orbit.altitude).toBe(orbit.limits.minAltitude);
    orbit.zoomBy(1e9, 0);
    expect(orbit.altitude).toBe(orbit.limits.maxAltitude);
  });

  it("keeps turning after a throw and comes to rest", () => {
    const orbit = new OrbitState({ lat: 0, lon: 0, altitude: 2 });
    orbit.beginDrag(0);
    orbit.drag(2, 0, 0.016, 16);
    orbit.drag(2, 0, 0.016, 32);
    orbit.endDrag(40, 8);
    const released = orbit.lon;
    let now = 40;
    let steps = 0;
    while (orbit.update(0.016, (now += 16)) && steps < 2000) steps++;
    expect(orbit.lon).toBeGreaterThan(released);
    expect(steps).toBeLessThan(2000);
    // A pointer that rested before the release stops the globe where it is.
    orbit.beginDrag(now);
    orbit.drag(2, 0, 0.016, now + 16);
    orbit.endDrag(now + 500, 400);
    expect(orbit.update(0.016, now + 516)).toBe(false);
  });

  it("flies along the great circle to the target", () => {
    const orbit = new OrbitState({ lat: 0, lon: 0, altitude: 2 });
    orbit.flyTo({ lat: 30, lon: 90 }, 0);
    expect(orbit.isFlying).toBe(true);
    let now = 0;
    while (orbit.isFlying && now < 5000) orbit.update(0.016, (now += 16));
    expect(orbit.lat).toBeCloseTo(30, 6);
    expect(orbit.lon).toBeCloseTo(90, 6);
    expect(orbit.altitude).toBeCloseTo(2, 6);
  });
});

describe("projection and picking", () => {
  it("hides what is on the far side", () => {
    const { engine, settle } = harness({ lat: 0, lon: 0, altitude: 2.4 });
    settle();
    const out = [0, 0];
    expect(engine.project(0, 0, 0, out)).toBe(true);
    expect(out[0]).toBeCloseTo(720, 3);
    expect(out[1]).toBeCloseTo(450, 3);
    expect(engine.project(20, 60, 0, out)).toBe(true);
    expect(engine.project(0, 100, 0, out)).toBe(false);
    expect(engine.project(0, 180, 0, out)).toBe(false);
    // Lifted points stay visible a little past the horizon, but not behind the globe.
    expect(engine.project(0, 76, 0, out)).toBe(false);
    expect(engine.project(0, 76, 0.2, out)).toBe(true);
    expect(engine.project(0, 180, 0.2, out)).toBe(false);
  });

  it("maps a pixel back to the ground", () => {
    const { engine, settle } = harness({ lat: 20, lon: -40, altitude: 1.5 });
    settle();
    const out = [0, 0];
    const ground = { lat: 0, lon: 0 };
    engine.project(35, -20, 0, out);
    expect(engine.unproject(out[0]!, out[1]!, ground)).toBe(true);
    expect(ground.lat).toBeCloseTo(35, 4);
    expect(ground.lon).toBeCloseTo(-20, 4);
    expect(engine.unproject(2, 2, ground)).toBe(false);
  });

  it("picks the mark under the pointer and nothing on the far side", () => {
    const { engine, settle } = harness({ lat: 50, lon: 8, altitude: 0.4 });
    engine.setReducedMotion(true);
    engine.setData({ cells: [cell("here", 50.5, 8.5, 4), cell("antipode", -50.5, -171.5, 4)] }, DEFAULT_LAYERS, undefined);
    settle();
    const out = [0, 0];
    engine.project(50.5, 8.5, 0, out);
    expect(engine.pickAt(out[0]!, out[1]!, 3)).toEqual({ type: "cell", id: "here" });
    expect(engine.pickAt(out[0]! + 60, out[1]! + 60, 3)).toBeNull();
    // The antipode projects to the same pixel region but must not be hit.
    const picked = pickScene(engine.scene, engine, 720, 450, { tolerance: 400, arcLimit: 0, countries: null });
    expect(picked).toEqual({ type: "cell", id: "here" });
  });
});

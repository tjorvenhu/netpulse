import "@fontsource/ibm-plex-sans/400.css";
import "@fontsource/ibm-plex-sans/500.css";
import "@fontsource/ibm-plex-mono/400.css";
import "../../ui/src/tokens.css";
import "./harness.css";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { CountryIndex } from "../src/core/countries";
import { loadWorld } from "../src/core/loadWorld";
import { GlobeView } from "../src/index";
import { DEFAULT_LOOK } from "../src/three/layers";
import { DEFAULT_LAYERS, TOGGLE_LAYER_KEYS, type ChoroplethKey, type EntityRef, type GlobeData, type GlobeEntity, type GlobeHandle, type GlobeLayers, type GlobeMode, type GlobeQuality, type GlobeViewState } from "../src/types";
import type { RendererAdapter } from "../src/view/adapter";
import { DEFAULT_FIXTURE, FIXTURE_CABLES, generateFixture } from "./fixture";

const params = new URLSearchParams(location.search);
const flag = (name: string, fallback: boolean): boolean => (params.has(name) ? params.get(name) !== "0" : fallback);
const num = (name: string, fallback: number): number => (params.has(name) ? Number(params.get(name)) : fallback);

function initialLayers(): GlobeLayers {
  const layers: GlobeLayers = { ...DEFAULT_LAYERS };
  const list = params.get("layers");
  if (list !== null) {
    const on = new Set(list.split(",").filter(Boolean));
    for (const key of TOGGLE_LAYER_KEYS) layers[key] = on.has(key);
  }
  const choropleth = params.get("choropleth");
  if (choropleth) layers.choropleth = choropleth as ChoroplethKey;
  return layers;
}

function initialView(): GlobeViewState {
  const [lat, lon, altitude] = (params.get("view") ?? "28,12,2.4").split(",").map(Number);
  return { lat: lat ?? 28, lon: lon ?? 12, altitude: altitude ?? 2.4 };
}

function initialSelection(): EntityRef | null {
  const value = params.get("select");
  if (!value) return null;
  const split = value.indexOf(":");
  return { type: value.slice(0, split) as EntityRef["type"], id: value.slice(split + 1) };
}

interface Perf {
  fps: number;
  cpuMs: number;
  calls: number;
  triangles: number;
  frames: number;
  renderer: string;
}

declare global {
  interface Window {
    __harness?: {
      globe: GlobeHandle | null;
      renderer(): RendererAdapter | null;
      data: GlobeData | undefined;
      perf: Perf;
      selected: GlobeEntity | null;
      pulse(count: number): void;
      loseContext(): void;
      restoreContext(): void;
    };
  }
}

const VIEWS: Record<string, GlobeViewState> = {
  "Europe and Africa": { lat: 28, lon: 12, altitude: 2.4 },
  Pacific: { lat: 5, lon: -165, altitude: 2.4 },
  Americas: { lat: 15, lon: -85, altitude: 2.4 },
  Asia: { lat: 25, lon: 105, altitude: 2.4 },
  "Europe, close": { lat: 49.5, lon: 9, altitude: 0.42 },
  "Benelux, closer": { lat: 51.2, lon: 5.2, altitude: 0.14 },
};

function Harness(): ReactNode {
  const globe = useRef<GlobeHandle>(null);
  const [land, setLand] = useState<CountryIndex | null>(null);
  const [showUi, setShowUi] = useState(flag("ui", true));
  const [mode, setMode] = useState<GlobeMode>((params.get("mode") as GlobeMode | null) ?? "auto");
  const [quality, setQuality] = useState<GlobeQuality>((params.get("quality") as GlobeQuality | null) ?? "auto");
  const [autoRotate, setAutoRotate] = useState(flag("auto", false));
  const [demo, setDemo] = useState(flag("demo", true));
  const [layers, setLayers] = useState(initialLayers);
  const [selected, setSelected] = useState<EntityRef | null>(initialSelection);
  const [dataMode, setDataMode] = useState(params.get("data") ?? "full");
  const [counts, setCounts] = useState({
    seed: num("seed", DEFAULT_FIXTURE.seed),
    cells: num("cells", DEFAULT_FIXTURE.cells),
    facilities: num("facilities", DEFAULT_FIXTURE.facilities),
    incidents: num("incidents", DEFAULT_FIXTURE.incidents),
    links: num("links", DEFAULT_FIXTURE.links),
  });
  const [time, setTime] = useState<string | null>(params.get("time"));
  const [cables, setCables] = useState(flag("cables", false));
  const [continuous, setContinuous] = useState(flag("continuous", false));
  const [streaming, setStreaming] = useState(flag("stream", false));
  const [activity, setActivity] = useState<string[]>([]);
  const [look, setLook] = useState<Record<string, number>>({ ...DEFAULT_LOOK });
  const [perf, setPerf] = useState<Perf>({ fps: 0, cpuMs: 0, calls: 0, triangles: 0, frames: 0, renderer: "" });
  const perfRef = useRef({ times: [] as number[], latest: perf, cpu: 0 });
  const selectedEntity = useRef<GlobeEntity | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    loadWorld("/globe/countries-110m.json", controller.signal).then(
      (world) => setLand(new CountryIndex(world)),
      () => undefined,
    );
    return () => controller.abort();
  }, []);

  // The fixture is pinned to the replay time when one is set, so screenshots are reproducible.
  const nowMs = useMemo(() => (time ? Date.parse(time) : Date.now()), [time]);
  const fixture = useMemo(() => (land ? generateFixture({ ...counts, nowMs }, land) : undefined), [land, counts, nowMs]);
  const data: Partial<GlobeData> | undefined = useMemo(() => {
    if (dataMode === "loading") return undefined;
    if (dataMode === "empty") return { cells: [], anchors: [], incidents: [], links: [], facilities: [], countries: [], bgp: [] };
    return fixture;
  }, [dataMode, fixture]);

  const renderer = useCallback((): RendererAdapter | null => {
    const root = document.querySelector("[data-globe-mode]") as (HTMLElement & { __globe?: RendererAdapter }) | null;
    return root?.__globe ?? null;
  }, []);

  const pulse = useCallback(
    (count: number) => {
      const cells = fixture?.cells ?? [];
      if (cells.length === 0) return;
      setActivity(Array.from({ length: count }, () => cells[Math.floor(Math.random() * cells.length)]!.id));
    },
    [fixture],
  );

  useEffect(() => {
    if (!streaming) return;
    const timer = setInterval(() => pulse(6), 700);
    return () => clearInterval(timer);
  }, [streaming, pulse]);

  useEffect(() => {
    const view = renderer();
    if (view) view.continuous = continuous;
  });

  useEffect(() => {
    window.__harness = {
      globe: globe.current,
      renderer,
      data: fixture,
      get perf() {
        return perfRef.current.latest;
      },
      get selected() {
        return selectedEntity.current;
      },
      pulse,
      loseContext() {
        const canvas = document.querySelector("canvas");
        (window as unknown as { __lose?: WEBGL_lose_context | null }).__lose = canvas?.getContext("webgl2")?.getExtension("WEBGL_lose_context") ?? null;
        (window as unknown as { __lose?: WEBGL_lose_context | null }).__lose?.loseContext();
      },
      restoreContext() {
        (window as unknown as { __lose?: WEBGL_lose_context | null }).__lose?.restoreContext();
      },
    };
  });

  const onFrame = useCallback((stats: { frames: number; cpuMs: number; calls: number; triangles: number; at: number; renderer: string }) => {
    const store = perfRef.current;
    store.times.push(stats.at);
    while (store.times.length > 0 && stats.at - store.times[0]! > 1000) store.times.shift();
    store.cpu = store.cpu === 0 ? stats.cpuMs : store.cpu * 0.9 + stats.cpuMs * 0.1;
    store.latest = { fps: store.times.length, cpuMs: store.cpu, calls: stats.calls, triangles: stats.triangles, frames: stats.frames, renderer: stats.renderer };
  }, []);

  useEffect(() => {
    if (!showUi) return;
    const timer = setInterval(() => setPerf({ ...perfRef.current.latest }), 500);
    return () => clearInterval(timer);
  }, [showUi]);

  const slider = (label: string, key: string, min: number, max: number, step: number): ReactNode => (
    <label className="h-row" key={key}>
      <span>{label}</span>
      <input type="range" min={min} max={max} step={step} value={look[key]} onChange={(event) => setLook({ ...look, [key]: Number(event.target.value) })} />
      <output>{look[key]?.toFixed(2)}</output>
    </label>
  );
  const choice = <T extends string>(label: string, value: T, options: readonly T[], set: (next: T) => void): ReactNode => (
    <>
      <h2>{label}</h2>
      <div className="h-buttons">
        {options.map((option) => (
          <button key={option} type="button" aria-pressed={option === value} onClick={() => set(option)}>
            {option}
          </button>
        ))}
      </div>
    </>
  );
  const toggle = (label: string, value: boolean, set: (next: boolean) => void): ReactNode => (
    <button type="button" aria-pressed={value} onClick={() => set(!value)}>
      {label}
    </button>
  );

  return (
    <div className="h-app">
      <GlobeView
        ref={globe}
        data={data}
        layers={layers}
        onLayersChange={setLayers}
        activity={activity}
        time={time ?? undefined}
        dataTime={dataMode === "full" ? nowMs - 12_000 : dataMode === "empty" ? null : undefined}
        cables={cables ? FIXTURE_CABLES : undefined}
        selected={selected}
        onSelect={(entity) => {
          selectedEntity.current = entity;
          setSelected(entity ? { type: entity.type, id: entity.id } : null);
        }}
        initialView={initialView()}
        autoRotate={autoRotate}
        quality={quality}
        mode={mode}
        storageKey={null}
        demo={demo}
        look={look}
        onFrame={onFrame}
        debug
      />
      {showUi ? (
        <>
          <div className="h-panel">
            <div className="h-buttons">
              <button type="button" onClick={() => setShowUi(false)}>
                Hide panel
              </button>
            </div>
            <h2>View</h2>
            <div className="h-buttons">
              {Object.entries(VIEWS).map(([name, view]) => (
                <button key={name} type="button" onClick={() => globe.current?.flyTo(view)}>
                  {name}
                </button>
              ))}
            </div>
            {choice("Mode", mode, ["auto", "3d", "2d"] as const, setMode)}
            {choice("Quality", quality, ["auto", "high", "medium", "low"] as const, setQuality)}
            {choice("Data", dataMode, ["full", "empty", "loading"] as const, setDataMode)}
            <h2>Time</h2>
            <div className="h-buttons">
              <button type="button" aria-pressed={time === null} onClick={() => setTime(null)}>
                now
              </button>
              {["2026-06-21T12:00:00Z", "2026-06-21T00:00:00Z", "2026-12-21T16:00:00Z", "2026-03-20T06:00:00Z"].map((value) => (
                <button key={value} type="button" aria-pressed={time === value} onClick={() => setTime(value)}>
                  {value.slice(5, 16).replace("T", " ")}
                </button>
              ))}
            </div>
            <h2>Scenario</h2>
            <div className="h-buttons">
              {toggle("auto rotate", autoRotate, setAutoRotate)}
              {toggle("demo tag", demo, setDemo)}
              {toggle("cables", cables, setCables)}
              {toggle("activity stream", streaming, setStreaming)}
              {toggle("render continuously", continuous, setContinuous)}
              <button type="button" onClick={() => pulse(20)}>
                activity burst
              </button>
              <button type="button" onClick={() => setSelected({ type: "incident", id: "inc-0" })}>
                select incident
              </button>
              <button type="button" onClick={() => setCounts({ ...counts, incidents: counts.incidents === 50 ? 8 : 50 })}>
                {counts.incidents === 50 ? "8 incidents" : "50 incidents"}
              </button>
              <button type="button" onClick={() => setCounts({ ...counts, seed: counts.seed + 1 })}>
                new seed
              </button>
              <button type="button" onClick={() => window.__harness?.loseContext()}>
                lose context
              </button>
              <button type="button" onClick={() => window.__harness?.restoreContext()}>
                restore context
              </button>
            </div>
            <h2>Earth shader</h2>
            {slider("saturation", "saturation", 0, 1, 0.01)}
            {slider("land gamma", "landGamma", 0.6, 2, 0.01)}
            {slider("land gain", "landGain", 0.2, 1.4, 0.01)}
            {slider("cold tint", "tintAmount", 0, 1, 0.01)}
            {slider("night floor", "nightFloor", 0, 0.8, 0.01)}
            {slider("flat light", "flatLight", 0.3, 1.2, 0.01)}
            {slider("city lights", "cityLights", 0, 1.5, 0.01)}
            {slider("specular", "specular", 0, 0.6, 0.01)}
            {slider("relief", "relief", 0, 6, 0.05)}
            {slider("rim", "rim", 0, 1, 0.01)}
            {slider("halo", "halo", 0, 1.2, 0.01)}
            {slider("halo height", "haloScale", 0.003, 0.04, 0.001)}
          </div>
          <dl className="h-perf" data-perf="">
            <dt>fps</dt>
            <dd>{perf.fps}</dd>
            <dt>frame cpu</dt>
            <dd>{perf.cpuMs.toFixed(2)} ms</dd>
            <dt>draw calls</dt>
            <dd>{perf.calls}</dd>
            <dt>triangles</dt>
            <dd>{perf.triangles.toLocaleString("en")}</dd>
            <dt>frames</dt>
            <dd>{perf.frames}</dd>
            <dd className="h-wide">{perf.renderer}</dd>
          </dl>
        </>
      ) : (
        params.get("ui") !== "0" && (
          <button type="button" className="h-toggle" onClick={() => setShowUi(true)}>
            Panel
          </button>
        )
      )}
    </div>
  );
}

createRoot(document.getElementById("root")!).render(<Harness />);

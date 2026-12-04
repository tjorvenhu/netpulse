// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { createElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { buildScene } from "../src/core/scene";
import { DEFAULT_LAYERS, type GlobeLayers } from "../src/types";
import type { RendererAdapter, RendererInit } from "../src/view/adapter";
import { Frame, type FrameProps } from "../src/view/Frame";
import { sampleData } from "./helpers";

/** Stands in for the WebGL engine: records what the frame component tells it. */
function createFakeRenderer() {
  const calls = {
    setData: vi.fn<RendererAdapter["setData"]>(),
    setReducedMotion: vi.fn<RendererAdapter["setReducedMotion"]>(),
    setAutoRotate: vi.fn<RendererAdapter["setAutoRotate"]>(),
    setSelected: vi.fn<RendererAdapter["setSelected"]>(),
    setTime: vi.fn<RendererAdapter["setTime"]>(),
    setVisible: vi.fn<RendererAdapter["setVisible"]>(),
    pulse: vi.fn<RendererAdapter["pulse"]>(),
    zoomBy: vi.fn<RendererAdapter["zoomBy"]>(),
    nudge: vi.fn<RendererAdapter["nudge"]>(),
    resetView: vi.fn<RendererAdapter["resetView"]>(),
    flyTo: vi.fn<RendererAdapter["flyTo"]>(),
    dispose: vi.fn<RendererAdapter["dispose"]>(),
  };
  let init: RendererInit | null = null;
  const factory = (options: RendererInit): RendererAdapter => {
    init = options;
    const adapter: RendererAdapter = {
      world: null,
      scene: buildScene(undefined, DEFAULT_LAYERS, { clusterDeg: 0, timeMs: 0 }),
      stats: { frames: 0, cpuMs: 0, calls: 0, triangles: 0, at: 0 },
      rendererName: "fake",
      continuous: false,
      setSize: () => undefined,
      setTheme: () => undefined,
      dragStart: () => undefined,
      dragBy: () => undefined,
      dragEnd: () => undefined,
      pointerAt: () => undefined,
      pickAt: () => null,
      groundAt: () => false,
      getView: () => ({ lat: 0, lon: 0, altitude: 2.4 }),
      project: () => false,
      ...calls,
    };
    return adapter;
  };
  return { calls, factory, init: () => init! };
}

let reducedMotion = false;

beforeEach(() => {
  reducedMotion = false;
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe(): void {}
      disconnect(): void {}
    },
  );
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query.includes("prefers-reduced-motion") ? reducedMotion : false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function mount(props: Partial<FrameProps>, fake = createFakeRenderer()) {
  const element = (next: Partial<FrameProps>) => createElement(Frame, { kind: "3d", createRenderer: fake.factory, ...next });
  const view = render(element(props));
  return { fake, rerender: (next: Partial<FrameProps>) => view.rerender(element(next)), container: view.container };
}

const lastLayers = (fake: ReturnType<typeof createFakeRenderer>): GlobeLayers => fake.calls.setData.mock.calls.at(-1)![1];

describe("props to renderer", () => {
  it("passes data and the default layers", () => {
    const data = sampleData();
    const { fake } = mount({ data });
    expect(fake.calls.setData).toHaveBeenCalled();
    const [passed, layers] = fake.calls.setData.mock.calls.at(-1)!;
    expect(passed).toBe(data);
    expect(layers).toEqual(DEFAULT_LAYERS);
  });

  it("toggles layers through props", () => {
    const data = sampleData();
    const onLayersChange = vi.fn();
    const { fake, rerender } = mount({ data, layers: { links: false }, onLayersChange });
    expect(lastLayers(fake).links).toBe(false);
    expect(lastLayers(fake).nodes).toBe(true);
    rerender({ data, layers: { links: true, nodes: false, choropleth: "latency" }, onLayersChange });
    expect(lastLayers(fake)).toMatchObject({ links: true, nodes: false, choropleth: "latency" });
  });

  it("toggles layers through the menu and reports the change", () => {
    const onLayersChange = vi.fn();
    const { fake } = mount({ data: sampleData(), onLayersChange });
    fireEvent.click(screen.getByRole("button", { name: "Layers" }));
    const dialog = screen.getByRole("dialog", { name: "Layers" });
    fireEvent.click(within(dialog).getByLabelText("Measured links"));
    expect(lastLayers(fake).links).toBe(false);
    expect(onLayersChange).toHaveBeenLastCalledWith(expect.objectContaining({ links: false }));
    fireEvent.click(within(dialog).getByLabelText("Latency"));
    expect(lastLayers(fake).choropleth).toBe("latency");
    // One shading at a time.
    fireEvent.click(within(dialog).getByLabelText("Packet loss"));
    expect(lastLayers(fake).choropleth).toBe("loss");
    fireEvent.click(within(dialog).getByLabelText("None"));
    expect(lastLayers(fake).choropleth).toBeNull();
  });

  it("offers the cable layer only when cables are passed", () => {
    mount({ data: sampleData() });
    fireEvent.click(screen.getByRole("button", { name: "Layers" }));
    expect(screen.queryByLabelText("Submarine cables")).toBeNull();
    cleanup();
    mount({ data: sampleData(), cables: [{ id: "x", name: "X", path: [[0, 0], [5, 5]] }] });
    fireEvent.click(screen.getByRole("button", { name: "Layers" }));
    expect(screen.getByLabelText("Submarine cables")).toBeTruthy();
  });

  it("forwards activity, selection, time and idle rotation", () => {
    const data = sampleData();
    const { fake, rerender } = mount({ data, autoRotate: true, time: "2026-06-21T12:00:00Z" });
    expect(fake.calls.setAutoRotate).toHaveBeenLastCalledWith(true);
    expect(fake.calls.setTime).toHaveBeenLastCalledWith(Date.parse("2026-06-21T12:00:00Z"));
    rerender({ data, activity: ["c1", { cell_id: "c2", results: 3 }], selected: { type: "incident", id: "i1" } });
    expect(fake.calls.pulse).toHaveBeenLastCalledWith([{ cell_id: "c1" }, { cell_id: "c2", results: 3 }]);
    expect(fake.calls.setSelected).toHaveBeenLastCalledWith({ type: "incident", id: "i1" });
    expect(fake.calls.setTime).toHaveBeenLastCalledWith(null);
  });

  it("disposes the renderer on unmount", () => {
    const { fake } = mount({ data: sampleData() });
    cleanup();
    expect(fake.calls.dispose).toHaveBeenCalledTimes(1);
  });
});

describe("reduced motion", () => {
  it("tells the renderer when the visitor prefers reduced motion", () => {
    reducedMotion = true;
    const { fake } = mount({ data: sampleData() });
    expect(fake.calls.setReducedMotion).toHaveBeenLastCalledWith(true);
  });

  it("leaves motion on otherwise", () => {
    const { fake } = mount({ data: sampleData() });
    expect(fake.calls.setReducedMotion).toHaveBeenLastCalledWith(false);
  });
});

describe("accessible alternative", () => {
  it("labels the canvas and describes the data as text", () => {
    const { container } = mount({ data: sampleData(), layers: { facilities: true }, onLayersChange: () => undefined });
    expect(screen.getByRole("img", { name: "Globe of the observed Internet" })).toBeTruthy();
    const summary = container.querySelector("[data-globe-summary]")!;
    expect(summary.textContent).toContain("4");
    expect(summary.textContent).toContain("16");
    const links = within(summary as HTMLElement).getAllByRole("link");
    // Both incidents are open; the default link target is the incident page.
    expect(links).toHaveLength(2);
    expect(links[0]!.getAttribute("href")).toBe("/incidents/i1");
  });

  it("says that data is loading, and when there is none", () => {
    const { container, rerender } = mount({});
    expect(container.querySelector("[data-globe-summary]")!.textContent).toContain("Loading");
    rerender({ data: { cells: [], anchors: [], incidents: [], links: [], facilities: [], countries: [], bgp: [] } });
    expect(container.textContent).toContain("No data");
  });

  it("uses the labels of the host", () => {
    mount({ data: sampleData(), labels: { layers: "Ebenen", zoomIn: "Vergrößern" } });
    expect(screen.getByRole("button", { name: "Ebenen" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Vergrößern" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Zoom out" })).toBeTruthy();
  });

  it("zooms and resets with the buttons and the keyboard", () => {
    const { fake, container } = mount({ data: sampleData() });
    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(fake.calls.zoomBy.mock.calls.at(-1)![0]).toBeLessThan(1);
    fireEvent.click(screen.getByRole("button", { name: "Zoom out" }));
    expect(fake.calls.zoomBy.mock.calls.at(-1)![0]).toBeGreaterThan(1);
    fireEvent.click(screen.getByRole("button", { name: "Reset view" }));
    expect(fake.calls.resetView).toHaveBeenCalledTimes(1);
    const stage = container.querySelector("[data-globe-stage]")!;
    fireEvent.keyDown(stage, { key: "ArrowLeft" });
    expect(fake.calls.nudge).toHaveBeenLastCalledWith(-1, 0);
    fireEvent.keyDown(stage, { key: "+" });
    expect(fake.calls.zoomBy.mock.calls.at(-1)![0]).toBeLessThan(1);
  });

  it("shows the selected entity in a card and closes it with Escape", () => {
    const onSelect = vi.fn();
    const data = sampleData();
    const { container } = mount({ data, selected: { type: "incident", id: "i1" }, onSelect });
    const card = container.querySelector("[data-globe-card]")!;
    expect(card.textContent).toContain("i1");
    // The stand-in renderer reports every point as hidden, so the card is not placed: query the DOM directly.
    expect(card.querySelector("a")!.getAttribute("href")).toBe("/incidents/i1");
    expect((card as HTMLElement).style.visibility).toBe("hidden");
    act(() => {
      fireEvent.keyDown(container.querySelector("[data-globe-stage]")!, { key: "Escape" });
    });
    expect(onSelect).toHaveBeenLastCalledWith(null);
  });
});

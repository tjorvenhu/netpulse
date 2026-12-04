"use client";

import { forwardRef } from "react";
import { Map2DRenderer } from "./map2d/Map2DRenderer";
import type { GlobeProps, HostProps } from "./props";
import type { GlobeHandle } from "./types";
import type { RendererFactory } from "./view/adapter";
import { Frame } from "./view/Frame";

const createMap: RendererFactory = (init) => new Map2DRenderer(init);

/**
 * The 2D map (Canvas 2D, Natural Earth projection): same props, layers and
 * interactions as the globe, without rotation. It is what visitors without
 * WebGL2 get, and those who prefer a static view.
 */
export const Map2D = forwardRef<GlobeHandle, GlobeProps & HostProps>(function Map2D(props, ref) {
  return <Frame ref={ref} kind="2d" createRenderer={createMap} {...props} />;
});

export default Map2D;

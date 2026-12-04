"use client";

import { forwardRef } from "react";
import type { GlobeProps, HostProps } from "./props";
import { GlobeEngine } from "./three/GlobeEngine";
import type { GlobeHandle } from "./types";
import type { RendererFactory } from "./view/adapter";
import { Frame } from "./view/Frame";

const createEngine: RendererFactory = (init) => new GlobeEngine(init);

/**
 * The 3D globe (WebGL2). This module pulls in three.js; load it lazily, or
 * use GlobeView, which does that and falls back to the 2D map.
 */
export const Globe = forwardRef<GlobeHandle, GlobeProps & HostProps>(function Globe(props, ref) {
  return <Frame ref={ref} kind="3d" createRenderer={createEngine} {...props} />;
});

export default Globe;

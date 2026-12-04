# The globe (`@netpulse/globe`)

The interactive globe of the overview page: a three.js scene with its own
shaders (no globe library), a Canvas 2D map with the same props as the
fallback, and a wrapper that picks between them. The design rules are in
[concept.md](concept.md), section "The globe". This document describes the
package as built: API, mounting, assets, look, performance and limits.

Code: `packages/globe/`. Licenses of the imagery: `packages/globe/NOTICE.md`.

## Mounting it in apps/web

1. **Dependency and transpiling.** The package is consumed as TypeScript
   source. In `apps/web/package.json`: `"@netpulse/globe": "workspace:*"`; in
   `next.config.ts`: `transpilePackages: ["@netpulse/globe"]`.
2. **Assets.** The earth textures and the country geometry are fetched at run
   time from `assetBaseUrl` (default `/globe`). Copy them into the public
   folder before `dev` and `build`:

   ```jsonc
   // apps/web/package.json
   "scripts": {
     "globe-assets": "netpulse-globe-assets public/globe",
     "predev": "pnpm globe-assets",
     "prebuild": "pnpm globe-assets"
   }
   ```

   (`netpulse-globe-assets` is the package's bin, `scripts/copy-assets.mjs`;
   add `public/globe/` to the app's `.gitignore`.) The files are immutable per
   package version; the reverse proxy may cache them long.
3. **Tokens.** The globe reads its colors from the CSS custom properties of
   `packages/ui/src/tokens.css` at run time. The app already loads that file
   globally; nothing else is needed. After a theme switch call
   `ref.current.refreshTheme()`.
4. **Client only.** `GlobeView` is a client component (`"use client"`). It
   renders a placeholder of the right size on the server and on first paint,
   then loads either the 3D chunk (three.js; 92 KB gzip in the harness build) or the 2D chunk
   (d3-geo, about 15 KB gzip) with `React.lazy`. A dynamic import with
   `ssr: false` is therefore not required; it is fine to import `GlobeView`
   from a client component directly:

   ```tsx
   "use client";
   import Link from "next/link";
   import { GlobeView, type GlobeData } from "@netpulse/globe";

   export function OverviewGlobe({ data, labels }: { data: GlobeData | undefined; labels: GlobeLabelsDe }) {
     return (
       <GlobeView
         data={data}
         labels={labels}
         locale="de"
         linkComponent={Link}
         autoRotate
         style={{ height: "min(100vh - 52px, 900px)" }}
       />
     );
   }
   ```

   The CSS Modules of the package come along through `transpilePackages`.
5. **Size.** The globe fills its container (`width: 100%; height: 100%`).
   Give the container a height (concept: as large as the viewport allows on
   wide screens, 60 vh on tablets and phones).
6. **Localization.** Every visible and spoken string comes from the `labels`
   prop (`GlobeLabels`, English defaults in `src/labels.ts`). The web app maps
   its dictionary (`messages/de/*.ts`) onto it. Country names use
   `Intl.DisplayNames` with `locale`.
7. **Credit.** Put the credit line from `NOTICE.md` on the page (e.g. in the
   footer or an "about the map" note).

## Public API

Entry points: `@netpulse/globe` (small: `GlobeView`, types, labels),
`@netpulse/globe/globe` (`Globe`, pulls in three.js), `@netpulse/globe/map2d`
(`Map2D`), `@netpulse/globe/core` (math, for tests and tools),
`@netpulse/globe/assets/*`.

### Components

- `GlobeView` (default choice): 3D when WebGL2 is available, else the 2D map;
  the visitor can switch (remembered in `localStorage`); a renderer that fails
  (shader error, lost context that does not come back) falls back to 2D
  through an error boundary inside the package.
- `Globe`: the 3D globe alone. `Map2D`: the 2D map alone (Natural Earth
  projection, d3-geo). Both take `GlobeProps` and the same handle.

### Props (`GlobeProps`; `GlobeViewProps` adds the last four)

| Prop | Type | Notes |
|---|---|---|
| `data` | `Partial<GlobeData> \| undefined` | `GET /api/v1/globe`. `undefined` = loading: the earth renders, layers fade in when data arrives. Empty arrays: earth alone, "no data" in the readout. |
| `layers` / `defaultLayers` / `onLayersChange` | `Partial<GlobeLayers>` | Controlled with `layers` + `onLayersChange`. `GlobeLayers` = booleans `nodes anchors facilities targets incidents links bgp cables daynight` + `choropleth: "health" \| "latency" \| "loss" \| "ipv6" \| "dns" \| "coverage" \| null`. |
| `activity` | `readonly (string \| CellActivity)[]` | Cell ids from the stream event `cell_activity`. Each new array pulses those cells once (throttled, near side only, off under reduced motion). |
| `time` | `Date \| number \| string` | Sun position and readout. Default: now, following the clock (the sun is moved about once a minute). Set it for replay. |
| `dataTime` | `Date \| number \| string \| null` | `Meta.freshness.newest_data_at` for "data age". |
| `cables` | `GlobeCable[]` | `{ id, name, path: [lon, lat][] }`. The package ships none; the layer only appears when given. |
| `selected` / `onSelect` / `onHover` | `EntityRef \| null`, `(GlobeEntity \| null) => void` | Controlled selection when `selected` is defined. |
| `initialView` | `{ lat, lon, altitude }` | Altitude in earth radii above the surface. Default `{ lat: 28, lon: 12, altitude: 2.4 }`. |
| `autoRotate` | `boolean` | 1°/s idle rotation, pauses on interaction, resumes after 5 s, off under reduced motion and while hidden or off screen. |
| `quality` | `"auto" \| "high" \| "medium" \| "low"` | See "Quality tiers". |
| `labels`, `locale` | `DeepPartial<GlobeLabels>`, BCP 47 | All strings. |
| `linkComponent` | `ComponentType<{ href, className?, children? }>` | e.g. `next/link`. Default `<a>`. |
| `hrefFor` | `(entity) => string \| null` | Default: `point.href`, `/incidents/<public_id>` for incidents. |
| `demo` | `boolean` | Shows "Demo data" in the readout. |
| `assetBaseUrl` | `string` | Default `/globe`. |
| `className`, `style` | | On the root element. |
| `onFrame`, `debug`, `look` | | Development only: frame stats, `__globe` on the root element, shader tuning. |
| `mode` | `"auto" \| "3d" \| "2d"` | GlobeView only. |
| `onModeChange` | `("3d" \| "2d") => void` | GlobeView only. |
| `staticWhenReducedMotion` | `boolean` | GlobeView only. With `mode="auto"`, reduced motion visitors start on the 2D map. Default `false` (they get the 3D globe without any motion). |
| `storageKey` | `string \| null` | GlobeView only. Default `"netpulse:globe:mode"`. |

### Handle (`ref`)

`GlobeHandle`: `flyTo({ lat, lon, altitude? }, { duration? })`, `resetView()`,
`zoomBy(factor)`, `getView()`, `refreshTheme()`.

### Data shapes

`src/types.ts` holds structural copies of `GlobeData`, `ProbeCell`,
`GlobePoint`, `GlobeIncident`, `GlobeLink`, `CountryState`, `GlobeBgpEvent`,
`ObservedState`, `Severity`, `IncidentStatus`, `NetworkType` from
`packages/api-client/src/types.ts`, so the package does not depend on the
client. A `GlobeData` from the client is accepted as is;
`tests/contract.test.ts` makes `pnpm typecheck` fail if the contract drifts.
Three optional fields are read when present and never invented when absent:
`ProbeCell.state` (otherwise: operational when the cell has online nodes,
unknown when not), `GlobeLink.id` (otherwise the array position),
`CountryState.dns_median_ms` (otherwise the DNS shading shows "no data"
everywhere). They are not part of the contract; adding them would be an
additive change to the API.

`GlobeEntity` is what `onSelect`/`onHover` receive: a tagged union over
`cell`, `cluster`, `point`, `incident`, `link`, `country`, `bgp`, `cable`,
each with `id`, `lat`, `lon` and the original record.

## What it draws

- **Earth.** Blue Marble day texture, desaturated (`saturation 0.34`) and
  darkened toward the palette; ocean from `--np-globe-space`/`--np-bg`/
  `--np-surface` tones; Black Marble city lights on the night side at
  restrained intensity; soft terminator from the sub-solar point of `time`
  (NOAA formulas, `src/core/sun.ts`); a faint ocean highlight; relief shading
  from the GEBCO elevation on medium and high. No clouds. The "Day and night"
  layer off gives a uniformly lit, darker data look.
- **Atmosphere.** A thin Fresnel rim in `--np-globe-atmosphere`, a little
  stronger on the day limb. No bloom, no glow sphere. Background
  `--np-globe-space`, no star field.
- **Borders** (Natural Earth 1:110m first, 1:50m on medium and high) as
  screen-space lines of constant width in `--np-globe-border`; a graticule in
  `--np-globe-graticule`. Country picking: ray to lat/lon, then
  point-in-polygon over a 3° bucket index of polygon bounding boxes.
- **Choropleths** (one at a time): a triangulated fill layer per country whose
  color comes from a small data texture (id map), so switching key or data
  only rewrites the texture. `unknown` and `insufficient_data` are hatched
  neutral, never green; `null` values show as "no data", never 0. Legend with
  unit and the no-data pattern.
- **Marks** (all instanced, flat on the surface): probe cells as discs (radius
  by `sqrt(nodes)`, clamped), clustered by zoom on a grid that widens toward
  the poles (counts preserved, deterministic); anchors as squares, data
  centers as hollow squares, IXPs and targets as hollow diamonds and triangles; incidents
  as rings of `radius_km` (default by severity) with a slow pulse only when
  `confirmed`, and their countries tinted; routing events as small markers,
  labeled "estimated position", fading out over 15 minutes.
- **Links.** Great-circle arcs, height proportional to length, slow dash
  offset in the direction of measurement, color by state; `as_path_estimate`
  dashed and labeled as estimate. Capped per quality tier (400/240/90) by a
  ranking that keeps every state represented and problems first.
- **DOM overlays.** Tooltip on hover, a card for the selection (with a link
  via `linkComponent`), hidden when the point is on the far side. Readout
  bottom left (camera lat/lon, UTC clock or replay time, data age, demo tag,
  "no data" note). Bottom right: legend, layer menu (checkboxes and one-of
  shading), 2D/3D switch, reset and zoom buttons.
- **Accessibility.** The canvas container is focusable with a label and
  instructions; arrows rotate, plus/minus zoom, Home resets, Escape clears
  the selection. A visually hidden summary lists counts per layer and the
  open incidents as links. States always carry a shape and a word.
- **Touch and scroll.** One finger rotates, two fingers zoom, a tap selects.
  The page keeps scrolling: until the globe has focus `touch-action` allows
  vertical panning, and the wheel only zooms with focus (or Ctrl/Cmd, which
  is how a trackpad pinch arrives); otherwise a hint says "Click the globe to
  zoom with the wheel".

## Quality tiers

| Tier | Gets it | Textures (day/night/aux) | Borders | Sphere | Links | DPR cap |
|---|---|---|---|---|---|---|
| high | desktop, 8k textures possible, 8+ cores, 8+ GB | 8k/8k/4k | 50m | 160 seg | 400 | 2 |
| medium | tablets, smaller desktops | 4k/4k/2k | 50m | 112 seg | 240 | 2 |
| low | phones, software renderers | 2k/2k/2k | 110m | 72 seg | 90 | 1.5 |

Every tier starts with the 2k textures and 110m borders (first paint about
374 KB: day 175 KB, night 46 KB, aux 49 KB, borders 104 KB) and upgrades in
the background. Decoding runs off the main thread (`createImageBitmap`), the
fill triangulation in slices of a few milliseconds.

## Rendering on demand

No frame is drawn when nothing changes. Idle rotation, camera flights, pulses
and the dash animation request frames while they run. The globe stops drawing
while the tab is hidden (`visibilitychange`) or the element is off screen
(`IntersectionObserver`). Data updates are diffed into the instanced buffers
by key (`InstanceTable`), only changed ranges are uploaded. Textures and
geometry are disposed on unmount. A lost WebGL context stops the loop and
everything is rebuilt on `webglcontextrestored`; if the context does not come
back, GlobeView switches to the 2D map.

## Assets

| File | Size | Source |
|---|---|---|
| `earth-day-2k.webp` | 175 KB | NASA Blue Marble: Next Generation, July 2004, topography and bathymetry |
| `earth-day-4k.webp` | 470 KB | same |
| `earth-day-8k.webp` | 1378 KB | same |
| `earth-night-2k.webp` | 46 KB | NASA Black Marble 2016 (3 km), reduced to a light mask |
| `earth-night-4k.webp` | 141 KB | same |
| `earth-night-8k.webp` | 406 KB | same |
| `earth-aux-2k.webp` | 49 KB | Natural Earth 1:50m land mask + Blue Marble GEBCO elevation |
| `earth-aux-4k.webp` | 116 KB | same |
| `countries-110m.json` | 104 KB | Natural Earth via world-atlas 2.0.2, with ISO alpha-2 codes |
| `countries-50m.json` | 726 KB | same |

Credits, URLs, SHA-256 checksums and license statements:
`packages/globe/NOTICE.md`. In short: NASA imagery is not subject to copyright
in the United States, NASA asks to be credited ("NASA Earth Observatory";
Blue Marble by Reto Stöckli; Black Marble 2016 by Joshua Stevens with VIIRS
data from Miguel Román, NASA GSFC) and must not appear to endorse the product.
Natural Earth is public domain; world-atlas is ISC licensed. Rebuild with
`pnpm --filter @netpulse/globe assets:fetch` (downloads to `.cache/sources`,
checks the checksums) and `assets:build`.

## Colors

The globe never hard-codes a color. `src/core/theme.ts` reads the tokens at
run time (`THEME_TOKENS`: `--np-globe-*`, `--np-ok/warn/crit/info/unknown`,
`--np-sev-*`, `--np-seq-1..6`, `--np-chart-nodata`, surfaces and text) and
passes them to the shaders as uniforms. The fallback values in that file are
used only when the stylesheet is missing; `tests/contract.test.ts` checks that
they equal `tokens.css`. Mixed colors (ocean, land tint, city lights) are
derived from tokens in `src/three/layers.ts` (`EarthLayer.setTheme`).

## Development harness

```bash
pnpm --filter @netpulse/globe dev      # Vite, http://127.0.0.1:5273 (next free port if taken)
```

Full-screen globe with controls for every prop, a seeded development fixture
(5,000 cells weighted toward populated regions, facilities at real metro
coordinates, incidents, links to resolver and cloud locations; labeled as
demo data), scenario buttons, the shader look sliders and a performance panel
(fps, CPU time per frame, draw calls, triangles, renderer). URL parameters:
`view=lat,lon,alt`, `time=<ISO>`, `layers=nodes,links,...`,
`choropleth=<key>`, `select=<type>:<id>`, `mode=2d`, `quality=low`,
`data=loading|empty`, `cells=`, `facilities=`, `incidents=`, `links=`,
`seed=`, `ui=0` (hide the panel), `continuous=1` (draw every frame).

Other scripts (all start the harness on a free port):

- `pnpm --filter @netpulse/globe shots [words] [--out dir] [--gpu]`: review
  screenshots into `.cache/shots`.
- `pnpm --filter @netpulse/globe perf [--swiftshader] [--size WxH] [--quality q]`:
  frame rate measurement (see below).
- `pnpm --filter @netpulse/globe test`: Vitest (geo math, sub-solar point
  against published values, clustering, point in polygon for sample cities,
  buffer diffing, far side, engine with a stub WebGL context, the React frame
  with a stand-in renderer, reduced motion, server rendering, the water mask
  of the textures, token and contract checks).
- `pnpm --filter @netpulse/globe test:e2e`: Playwright smoke tests on the
  harness (canvas draws, hover and click on a known cell, layer menu,
  keyboard, 2D/3D switch, lost context, 2D fallback without WebGL).

## Performance

Measured on 2026-12-04 with `pnpm --filter @netpulse/globe perf` (script
`scripts/measure-perf.mjs`): headless Chromium 159, the harness with the
development fixture at full load (5,000 cells, 500 facilities, 50 incidents,
300 links, every mark layer on), the camera moved every frame as by a
dragging visitor, continuous rendering, Chromium's frame rate limit and vsync
switched off, 6 s per scenario on the GPU and 4 s in software. Frame times
are intervals between `requestAnimationFrame` callbacks; "main thread" is the
CPU time of the globe's own frame work. Device pixel ratio 1.

**Real GPU** (ANGLE D3D11 on an NVIDIA GeForce RTX 4080, AMD Ryzen 7 3700X),
2560x1440, quality "high":

| Scenario | fps | frame ms mean / p95 / p99 | main thread ms p50 / p95 | draw calls | triangles |
| --- | ---: | ---: | ---: | ---: | ---: |
| overview, rotating | 715.9 | 1.4 / 2.2 / 3.0 | 0.20 / 0.40 | 9 | 258,340 |
| Europe close, panning (5,658 marks) | 562.0 | 1.8 / 3.1 / 4.3 | 0.30 / 0.80 | 9 | 427,504 |
| overview with latency shading, rotating | 649.0 | 1.5 / 2.6 / 4.2 | 0.20 / 0.40 | 9 | 258,340 |
| 2D map, panning | 91.9 | 10.9 / 23.3 / 27.1 | 2.00 / 4.50 | (canvas) | |

**Software** (SwiftShader, Vulkan, on the same CPU), 1440x900, quality "low"
(what "auto" picks for a software renderer):

| Scenario | fps | frame ms mean / p95 | main thread ms p50 / p95 |
| --- | ---: | ---: | ---: |
| overview, rotating | 4.6 | 218 / 483 | 0.8 / 5.0 |
| Europe close, panning | 4.2 | 240 / 283 | 0.7 / 0.9 |
| overview with latency shading, rotating | 4.2 | 237 / 250 | 0.7 / 2.5 |
| 2D map, panning | 60.0 | 16.7 / 16.7 | 1.9 / 3.5 |

What this does and does not show:

- The RTX 4080 is a high-end GPU, not the mid-range laptop GPU of the target
  (60 fps at 1440p). No mid-range GPU was available for measuring. The
  headroom is large (1.4 to 1.8 ms per frame, 9 draw calls, under 1 ms of
  main thread work), but the claim "60 fps on a mid-range laptop" is not
  measured. Re-measure on such a device with `perf --size 2560x1440
  --quality high` (or open the harness and read the performance panel).
- Main thread work per frame is below 1 ms at p95 in every 3D scenario, so a
  weaker GPU is the limit, not JavaScript.
- Without WebGL hardware the 3D globe is not usable (4 fps); GlobeView only
  picks 3D when WebGL2 is available, and the 2D map holds 60 fps in software.
- The 2D map on the GPU shows long frames at p95 (23 ms) at 2560x1440 while
  panning with all layers; that is Canvas 2D drawing about 1,500 marks and
  300 arcs per frame.
- Idle cost: with nothing moving no frame is drawn (covered by
  `tests/engine.test.ts`, "rendering on demand").

## Screenshots

Final review screenshots: `docs/design/screenshots/globe/` (headless Chromium,
WebGL on SwiftShader: `--use-gl=angle --use-angle=swiftshader
--enable-unsafe-swiftshader`; reduced motion; the tier a real device of that
size gets: high at 1440 px and wider, medium for tablets, low for phones).

| File | Shows |
| --- | --- |
| `europe-africa-1920.webp`, `-820`, `-390` | overview, desktop, tablet, phone |
| `pacific-1440.webp` | Pacific side, sun over the Pacific |
| `night-side-1920.webp` | night side with city lights |
| `terminator-1440.webp` | equinox evening, terminator over Africa |
| `europe-dense-1440.webp`, `-390` | Europe close, single cells, facilities |
| `benelux-close-1440.webp` | closest zoom with all point kinds |
| `incident-selected-1440.webp`, `-390` | incident card |
| `layer-menu-1440.webp`, `-390` | layer menu |
| `data-look-1440.webp` | day and night layer off |
| `choropleth-{health,latency,loss,ipv6,dns,coverage}-1440.webp` | each shading with legend |
| `map2d-1440.webp`, `map2d-390.webp`, `map2d-health-1440.webp`, `map2d-europe-1440.webp` | 2D map |
| `empty-1440.webp` | no data: earth alone, note in the readout |
| `harness-panel-1440.webp` | development harness with performance panel |

Defects found and fixed in the last review round: bands of false land in the
water mask north of Norway (antimeridian ring in the mask, visible at close
zoom), cluster discs too large at overview, the hairline of the layer menu
running beside the second heading, the state shading painting the world in
full green.

## Known limitations

- The terminator and city lights use the sub-solar point only; there is no
  atmospheric refraction or twilight model beyond a soft gradient.
- Clusters merge cells on a fixed grid per zoom level; at the grid edges two
  neighbouring clusters can sit close together.
- Choropleth fills follow Natural Earth admin 0 shapes. Four 1:50m features
  have no ISO code (Somaliland, N. Cyprus, Indian Ocean Territories, Siachen
  Glacier) and never receive data.
- Routing event positions are estimates from the origin AS registration
  country and are labeled as such; they are not locations of the event.
- The 2D map has no imagery: no city lights, the night side is a shaded area
  with three twilight steps.
- Visual review ran on SwiftShader. Colors and line widths were checked
  there; on real GPUs anti-aliasing is better, the look is otherwise the same.

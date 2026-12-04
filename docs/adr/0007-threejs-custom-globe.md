# ADR 0007: A custom globe with Three.js instead of CesiumJS or MapLibre

Status: accepted

## Context

The globe is the centre of the public overview. The design concept
(`../design/concept.md`) asks for a specific picture:

- real imagery, desaturated and darkened toward the palette, with city lights on the night
  side and a terminator that follows the real sun position for the shown time,
- thin borders, an almost invisible graticule, a narrow atmosphere rim, no bloom,
- data as flat marks on the surface: discs for node cells, squares for anchors, diamonds for
  exchanges, rings for incidents, thin arcs for measured relations,
- a 2D map in the same style where WebGL is not available.

What the globe does not need: street level detail, terrain, buildings, or zoom below the size
of a grid cell. Community nodes are never shown finer than a cell of one degree
(`../privacy.md`).

## Decision

`packages/globe` renders the globe with Three.js and its own shaders, and provides a 2D canvas
fallback with the same layers. Imagery is NASA Blue Marble and Black Marble, borders come from
Natural Earth. The architecture overview records both sources as public domain. The files are
shipped with the application, so the globe needs no external tile or imagery service.

## Alternatives considered

**CesiumJS.** A complete virtual globe: accurate ellipsoid, terrain, 3D Tiles, time-dynamic
data, camera and picking included. Rejected:

- Its strengths are the things this product does not show. The wanted look (custom day and
  night blend, palette-toned imagery, restrained atmosphere) means replacing or fighting large
  parts of its rendering.
- It is a large dependency with its own deployment needs. It requires static files (workers,
  assets, widgets) to be hosted next to the application and a base URL to find them.
- Its quickstart builds on Cesium ion with an access token for global imagery and terrain.
  The observatory should not depend on a third party account to draw its main view.

**MapLibre GL JS.** A vector tile map renderer that supports a globe mode since version 5.0.0.
Rejected:

- It draws tiles according to a style document. It needs a tile source: tiles hosted by the
  installation or a tile service. Both are more infrastructure than a few textures.
- The night side with city lights and a real terminator, and the atmosphere, are not things a
  map style expresses. They would be custom layers on top of a renderer built for something
  else.
- Its main gift, seamless zoom to street level, is unwanted here.

**A 2D map only.** Cheapest, accessible, fast everywhere. Rejected as the primary view because
the subject is global and paths across the date line and the poles read badly on a flat map. It
is kept as the fallback.

## Consequences

Good:

- Full control over the picture and over what is loaded. The draw loop does only what the
  design needs.
- No external service at runtime and no access token.
- One dependency for rendering, with small helpers for projection and geometry.

Costs and risks:

- Everything a globe library gives for free has to be written and maintained: camera control
  with inertia and limits, picking of marks, great circle arcs, the date line, label placement,
  level of detail, resize and device pixel ratio handling, context loss.
- Shaders are code few contributors can review.
- Two renderers. The 2D fallback must show the same layers and states, and every new layer has
  to be built twice.
- Performance on weak graphics hardware and on phones is the project's own problem. It needs a
  frame budget, a reduced mode and tests on real devices.
- A canvas is opaque to assistive technology. Everything the globe shows must also exist as
  text or tables on the same page. That is a requirement on the pages, not something the globe
  can solve.
- Textures are large files. They need sensible sizes per device class and long cache lifetimes.
- No path to terrain, buildings or street maps. If the product ever needs them, this decision
  is reversed, not extended.
- Three.js changes its API between releases. Upgrades need a visual check.

## When to revisit

If a future product needs city level maps (for example a view of facilities inside a metro
area), use a map renderer for that view and keep the globe for the global one.

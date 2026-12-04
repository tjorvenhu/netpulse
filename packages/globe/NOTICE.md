# Notices for @netpulse/globe

The files in `assets/` are derived from the works below. They were built with
`scripts/fetch-sources.mjs` (download, SHA-256 check) and
`scripts/build-textures.mjs` / `scripts/build-geo.mjs` (resize, tone, encode).
The sources themselves are not part of the repository.

## Earth day texture: `earth-day-{2k,4k,8k}.webp`

- Work: Blue Marble: Next Generation, July 2004, with topography and bathymetry
  (`world.topo.bathy.200407.3x21600x10800.jpg`).
- Source: NASA Earth Observatory,
  `https://assets.science.nasa.gov/content/dam/science/esd/eo/images/bmng/bmng-topography-bathymetry/july/world.topo.bathy.200407.3x21600x10800.jpg`
  (SHA-256 `d225f1f35a6448a4d1d8f6de6e48f3433e470085b70a35800e64f384f269a7b0`).
- Credit: "Blue Marble: Next Generation was produced by Reto Stöckli, NASA Earth
  Observatory (NASA Goddard Space Flight Center)." NASA asks that anyone using
  or republishing it credit "NASA Earth Observatory".
- Changes: resized to 2048x1024, 4096x2048 and 8192x4096 (Lanczos), WebP.
  Desaturation and darkening happen in the shader, not in the file.

## Relief and water mask: `earth-aux-{2k,4k}.webp`

- Elevation: `gebco_08_rev_elev_21600x10800.jpg` from the Blue Marble: Next
  Generation topography set, NASA Earth Observatory, based on GEBCO_08
  (`https://assets.science.nasa.gov/content/dam/science/esd/eo/images/bmng/topography/gebco_08_rev_elev_21600x10800.jpg`,
  SHA-256 `aeecb1d0ae367f836e95f5fec8edcacf37df423f07f9ecaa1739debab8985b58`).
  Credit: NASA Earth Observatory; GEBCO.
- Land mask: Natural Earth 1:50m land, via `world-atlas` (see below).
- Changes: one gray channel, 0 for water, 48 to 255 for land by elevation.

## Night lights: `earth-night-{2k,4k,8k}.webp`

- Work: Earth at Night (Black Marble) 2016, color map at 3 km
  (`BlackMarble_2016_3km.jpg`).
- Source: NASA Earth Observatory / Visible Earth, image record 144898,
  `https://assets.science.nasa.gov/content/dam/science/esd/eo/images/imagerecords/144000/144898/BlackMarble_2016_3km.jpg`
  (SHA-256 `230aac448ae68c358be433dd518888cccb3a85ccf66f7b44326441c324ad6725`).
- Credit: NASA Earth Observatory images by Joshua Stevens, using Suomi NPP
  VIIRS data from Miguel Román, NASA's Goddard Space Flight Center.
- Changes: reduced to a single gray light mask (blue background and ice
  removed), resized to three tiers with a gain per tier, WebP.

## Country borders and shapes: `countries-{110m,50m}.json`

- Work: Natural Earth 1:110m and 1:50m admin 0 countries, as TopoJSON from
  `world-atlas` 2.0.2 by Mike Bostock.
- Natural Earth: "All versions of Natural Earth raster + vector map data found
  on this website are in the public domain. No permission is needed to use
  Natural Earth. Crediting the authors is unnecessary."
  (`https://www.naturalearthdata.com/about/terms-of-use/`). Credit given anyway:
  Made with Natural Earth.
- `world-atlas` is published under the ISC license, Copyright 2013-2019 Michael
  Bostock. Permission to use, copy, modify, and/or distribute this software for
  any purpose with or without fee is hereby granted, provided that the above
  copyright notice and this permission notice appear in all copies.
- Changes: the `land` object is removed, each country carries its ISO 3166-1
  alpha-2 code (mapped from the numeric id with `i18n-iso-countries`, Kosovo
  as `XK`).

## License of the NASA imagery

NASA material is generally not subject to copyright in the United States
(NASA Images and Media Usage Guidelines,
`https://www.nasa.gov/nasa-brand-center/images-and-media/`). NASA should be
acknowledged as the source. The use must not state or imply that NASA endorses
NetPulse. The images above contain no NASA logos or identifiers.

Suggested credit line on the website: "Earth imagery: NASA Earth Observatory
(Blue Marble: Next Generation, Reto Stöckli; Black Marble 2016, Joshua Stevens
and Miguel Román). Borders: Natural Earth."

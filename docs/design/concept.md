# Design concept

NetPulse looks like an instrument that is in use, not like a product page about an instrument.
The reference is a control room wall and a scientific data portal: dense, calm, exact.

## Principles

1. **Data first.** The first screen is the live state of the observed Internet. No hero section,
   no slogan above the fold, no marketing copy between the visitor and the data.
2. **One composition, not a grid of cards.** The overview is a single dark field. The globe sits
   in it. Status, incidents and events are set around it as columns separated by hairlines and
   whitespace. Boxes with borders are for things that float or that are tables.
3. **Honest about uncertainty.** Every aggregate shows how many nodes, networks and countries it
   rests on and how old it is. "No data" and "insufficient data" have their own look (hatched
   neutral, never green, never zero).
4. **Color means something.** Green: live or operational. Amber: degraded or suspected. Red:
   confirmed outage. Blue: informational. Gray: unknown. Nothing else is colored. Status always
   has a second carrier: shape (`StatusMark`: filled circle, triangle, diamond, hollow circle,
   hatched circle) and a word.
5. **Numbers are typeset.** Tabular figures everywhere, mono for addresses, ASNs, prefixes,
   hashes, versions. Units are smaller and dimmer than values. Right-align numeric columns.
6. **Quiet motion.** Things move when data changes: a node cell pulses once when results arrive,
   a number rolls to its new value, a line extends. Nothing loops for decoration. The idle globe
   rotates slowly and stops on interaction. `prefers-reduced-motion` turns all of it off.

## Identity

- **Type:** IBM Plex Sans for interface and headings, IBM Plex Mono for technical values. Large
  headings are set tight (`--np-tracking-tight`), medium weight, not bold. Small labels are
  uppercase 11 px with `--np-tracking-label`, used sparingly: for column heads and axis labels,
  not as an eyebrow above every heading.
- **Signature elements:**
  - the pulse mark: a short waveform, used in the logo and as the live indicator;
  - hairline rules with a short brighter tick at the left end to open a section;
  - coordinate and time readouts in mono, bottom left of the globe (camera lat/lon, UTC clock,
    data age), like the legend of a scientific figure;
  - the coverage line: every aggregate ends with `n nodes · n networks · n countries`.
- **Surfaces:** `--np-bg` for the page, `--np-surface` for tables and panels, one step up for
  hover and selected. Radii stay at 4 to 6 px. No glass, no gradients as decoration, no glow.
  The only gradient is the atmosphere of the globe and the fade under a chart line.

## The globe

- Real imagery, toned down. NASA Blue Marble day texture, desaturated and darkened toward the
  palette; city lights (Black Marble) on the night side; the terminator follows the real sun
  position for the current time (or the replay time).
- Thin country borders and an almost invisible graticule. A narrow atmosphere rim in
  `--np-globe-atmosphere`, no bloom.
- Data sits on the surface as flat marks: node cells as small discs sized by node count, anchors
  as squares, IXPs as diamonds, incidents as rings whose radius is the affected area. Arcs only
  for measured relations, drawn thin, with direction shown by a slow dash offset. Estimated paths
  are dashed and labeled as estimates.
- Bottom left: readout. Bottom right: layer switch and zoom. Top right of the globe: nothing.
- Without WebGL: a 2D map in the same style (Natural Earth projection), same layers, same
  interactions except rotation.

## Layout

- **Navigation:** 52 px, one line: mark and name, sections as plain text links (current one with a
  2 px accent underline), on the right search, API, account, and the one outlined button
  "Join network".
- **Overview, wide screens:** three columns in one field. Left 320 px: state of the observed
  Internet in words, then the key figures as a definition list with hairlines. Center: the globe,
  as large as the viewport allows. Right 380 px: open incidents, then routing events. Below, full
  width: availability timeline and the resolver table, as two panels.
- **Laptop (under 1200 px):** right column moves below the globe as two columns.
- **Tablet and phone:** globe on top at 60 vh, then state, incidents, figures, tables. Tables
  become two-line rows; nothing scrolls sideways except explicit data tables in the operations
  center.
- **Operations center:** fixed sidebar 232 px with grouped navigation, collapsible to icons. Top
  bar with global search (Ctrl/Cmd K), platform state and account. Pages are a header line with
  title, a one-line description and actions, then filters, then a dense table or a detail layout
  with tabs. 36 px rows, 30 px in dense mode.

## Components (packages/ui)

Button, IconButton, Link, Input, Textarea, Select, Combobox, Checkbox, Switch, RadioGroup,
SegmentedControl, Tabs, Tooltip, Popover, Menu, Dialog, ConfirmDialog, Drawer, Toast, Banner,
StatusMark, StatusText, SeverityTag, Tag, Kbd, Skeleton, EmptyState, ErrorState, DataTable
(virtualized, sortable, column picker, selection, sticky head), Pagination, FilterBar,
DefinitionList, Stat, CoverageLine, Freshness, TimeAgo, Sparkline, TimeSeriesChart, BarList,
Histogram, Heatmap, CodeBlock with copy, CommandPalette, PageHeader, Sidebar, Section.

## Copy

- Say what is measured, by how many nodes, since when. "Resolution time is 3 times the normal
  value from 14 of 31 nodes in 6 networks."
- No exclamation marks, no superlatives, no promises. No dashes as punctuation.
- States are always the same five words: operational, degraded, outage, unknown, insufficient
  data. German: in Betrieb, eingeschränkt, Ausfall, unbekannt, zu wenig Daten.

## What we do not do

Hero with gradient text. Eyebrow labels over every heading. Bento grid of rounded cards. Glass
panels. Neon on black. Decorative charts. Logos of "customers". Stock or generated illustrations.
Pills around every word. A global "Internet health score" without a documented formula.

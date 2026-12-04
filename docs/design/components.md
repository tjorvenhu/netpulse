# Component reference

This file lists every component of `packages/ui` for the teams that build pages. Each entry says
what the component is for, where to import it from, which props matter, and shows a minimal use.
The rules behind the components are in `docs/design/concept.md`. That file is binding. This one
is the how-to.

The living reference is the page `/dev/ui` of the operations center (`apps/admin`). It renders
every component in its real states from the same code the pages use. Every entry there has an
anchor of the form `#c-<name in lower case>`, for example `/dev/ui#c-datatable`. The page exists
in development builds, and in production builds only when `NETPULSE_DEV_UI=1` is set.

Props are listed as they are in the source. The source is the authority: when this file and a
`Props` interface disagree, the interface is right and this file needs a fix.

Contents:

1. [Setup](#setup)
2. [Tokens and utilities](#tokens-and-utilities)
3. [Rules every page follows](#rules-every-page-follows)
4. [Page structure](#page-structure)
5. [Status](#status)
6. [Text and values](#text-and-values)
7. [Actions](#actions)
8. [Forms](#forms)
9. [Overlays](#overlays)
10. [Navigation](#navigation)
11. [Table](#table)
12. [Charts](#charts)
13. [Community](#community)
14. [Feedback and states](#feedback-and-states)
15. [Sign-in](#sign-in)
16. [Helpers](#helpers)
17. [Adding a component](#adding-a-component)

## Setup

### Entry points

| Import | Holds |
|---|---|
| `@netpulse/ui` | All components except charts, plus the helpers |
| `@netpulse/ui/charts` | `Sparkline`, `TimeSeriesChart`, `PercentileBand`, `Histogram`, `BarList`, `Heatmap` |
| `@netpulse/ui/styles.css` | Global stylesheet: tokens, fonts, reset, focus ring, utility classes |
| `@netpulse/ui/tokens.css` | The tokens alone |

The root layout of an app imports the stylesheet once:

```tsx
import '@netpulse/ui/styles.css';
```

The packages are consumed as TypeScript source. There is no build step between a change in
`packages/ui` and the apps.

### UiProvider

`UiProvider` gives the design system what it needs once per app: the link component of the
framework, client navigation for menu and list entries with an `href`, the toast region
(`ToastProvider`) and the dialog behind `useConfirm()` (`ConfirmProvider`). It goes inside
`I18nProvider` and passes the locale on to the built-in screen reader strings of the controls.

Props:

- `link`: the link component of the framework, for example a wrapper around `next/link`.
- `navigate`: client navigation, for example `router.push`.

```tsx
'use client';

import NextLink from 'next/link';
import { useRouter } from 'next/navigation';
import { I18nProvider } from '@netpulse/i18n/react';
import { UiProvider, type LinkComponentProps } from '@netpulse/ui';

function AppLink({ href, ...rest }: LinkComponentProps) {
  return <NextLink href={href} {...rest} />;
}

export function Providers({ locale, children }) {
  const router = useRouter();
  return (
    <I18nProvider locale={locale}>
      <UiProvider link={AppLink} navigate={(href) => router.push(href)}>
        {children}
      </UiProvider>
    </I18nProvider>
  );
}
```

Both apps already have this in `src/app/providers.tsx`. A page never mounts `UiProvider`,
`ToastProvider`, `ConfirmProvider` or `LinkProvider` itself.

## Tokens and utilities

### Tokens

All colors, sizes and durations are CSS custom properties in `packages/ui/src/tokens.css`. Their
names start with `--np-`. Styles use tokens only. Hex and `rgb()` literals outside `tokens.css`
fail the lint.

| Group | Tokens |
|---|---|
| Surfaces | `--np-bg`, `--np-bg-raised`, `--np-surface`, `--np-surface-2`, `--np-surface-3`, `--np-overlay` |
| Lines | `--np-line`, `--np-line-strong`, `--np-line-faint` |
| Text | `--np-text`, `--np-text-2`, `--np-text-3`, `--np-text-disabled`, `--np-text-inverse` |
| Accent | `--np-accent`, `--np-accent-strong`, `--np-accent-dim`, `--np-accent-bg`, `--np-accent-line` |
| Status | `--np-ok`, `--np-warn`, `--np-crit`, `--np-info`, `--np-unknown`, each with a `-bg` variant |
| Severity | `--np-sev-informational`, `--np-sev-minor`, `--np-sev-moderate`, `--np-sev-major`, `--np-sev-critical` |
| Chart series | `--np-chart-1` to `--np-chart-8` |
| Chart frame | `--np-chart-grid`, `--np-chart-axis`, `--np-chart-band`, `--np-chart-nodata` |
| Sequential ramp | `--np-seq-1` to `--np-seq-6` |
| No data | `--np-hatch`, `--np-hatch-line` |
| Fonts | `--np-font-sans`, `--np-font-mono` |
| Type scale | `--np-text-2xs`, `-xs`, `-sm`, `-md`, `-lg`, `-xl`, `-2xl`, `-3xl`, `-4xl` |
| Weights | `--np-weight-regular`, `--np-weight-medium`, `--np-weight-semibold` |
| Spacing | `--np-space-1`, `-2`, `-3`, `-4`, `-5`, `-6`, `-8`, `-10`, `-12`, `-16`, `-20` |
| Radii | `--np-radius-xs`, `-sm`, `-md`, `-lg`, `-full` |
| Elevation | `--np-shadow-pop`, `--np-shadow-dialog`, `--np-focus-ring` |
| Measures | `--np-nav-height`, `--np-sidebar-width`, `--np-sidebar-collapsed`, `--np-content-max`, `--np-page-gutter`, `--np-row-height`, `--np-row-height-dense`, `--np-control-height-sm`, `--np-control-height`, `--np-control-height-lg`, `--np-section-tick` |
| Motion | `--np-dur-fast`, `--np-dur`, `--np-dur-slow`, `--np-dur-pulse` |

The section "Foundations" of `/dev/ui` shows every token with its current value.

Canvas code cannot use CSS variables. It reads tokens at run time with `readToken` (see
[Helpers](#helpers)).

### Utility classes

`styles.css` defines a small set of global classes. There are no others, and pages do not add
more.

| Class | Use |
|---|---|
| `.np-page` | Page container: maximum content width, gutter, vertical padding |
| `.np-stack` | Vertical flow of the parts of a page with the standard gap |
| `.np-mono` | Technical values: addresses, ASNs, prefixes, hashes, versions. Mono, tabular figures, slashed zero |
| `.np-label` | Small uppercase label for column heads and axis labels. Not a line above headings |
| `.np-visually-hidden` | Text for screen readers only |
| `.np-skip-link` | First focusable element of a page. Jumps over the navigation. Visible only with focus |

```tsx
<div className="np-page">
  <a className="np-skip-link" href="#content">{t('ui.nav.skipToContent')}</a>
  <main id="content" className="np-stack">
    <PageHeader title={t('routes.nodes.title')} />
    <Section title={t('nodes.list')}>...</Section>
  </main>
</div>
```

## Rules every page follows

### Status is shape, color and word

A state is never shown by color alone. Every state has its own shape, and the word stands next
to it unless space forbids it.

| Observed state | Shape |
|---|---|
| `operational` | Filled circle |
| `degraded` | Filled triangle |
| `outage` | Filled diamond |
| `unknown` | Hollow ring |
| `insufficient_data` | Hatched circle |

Node statuses add the lifecycle of a node: `online`, `degraded`, `offline`, `pending`,
`maintenance`, `updating`, `quarantined`, `revoked`, `retired`. Each has its own mark.

- Use `StatusText` and `NodeStatusText` by default. They render mark and word.
- Use `StatusMark` and `NodeStatusMark` alone only in dense places, and then pass `label`, so the
  mark has an accessible name.
- Severity is `SeverityTag`: five rising bars, as many filled as the level.
- Need for coverage is `NeedLevel`: four squares, no status color.
- Message tones (`Banner`, toast) have one icon outline per tone: square, circle with i, circle
  with check, triangle, octagon.

### `null` is "no data"

A missing value is shown as the words "no data", never as `0` and never as a dash.

- `Value` and `Stat` take `number | null | undefined` and render `NoData` for a missing value.
  Pass the value of the API as it is. Do not write `value ?? 0`.
- `NoData` is the building block for places without a number component.
- `CountryLabel`, `AsnLabel`, `TimeAgo`, `Freshness` and `CoverageLine` do the same for their
  types.
- In charts a `null` point breaks the line. `Heatmap` and `BarList` show the hatch. A chart
  without any value shows the "no data" state.
- In `DataTable`, an `accessor` that returns `null`, `undefined` or `NaN` renders "no data" and
  sorts last in both directions.

`EmptyState` is a different thing: a list that has loaded and holds nothing.

### Demo data is labelled

In demo mode (`NEXT_PUBLIC_NETPULSE_DEMO=1`) the numbers are synthetic. They never appear
unlabelled.

- `DemoBanner` sits above the navigation of both apps for as long as demo mode is on. It cannot
  be dismissed. The app shell renders it. Pages do not.
- `DemoTag` marks one surface whose data comes from the demo fixture provider. Render it from
  the envelope: `{meta?.demo ? <DemoTag /> : null}`.
- `PageHeader`, `Panel`, `DataTable` and `TimeSeriesChart` have a `demo` prop that places the
  tag for you. Pass `meta?.demo`.

### Strings of the components

The components bring their own strings: "no data", "Try again", "Rows per page", the state
words, the names of months and countries. They are in the shared namespaces of `packages/i18n`
(`src/messages/en/*.ts` and `src/messages/de/*.ts`: `common`, `state`, `ui`, `controls`,
`table`, `charts`, `contrib`). A component reads them with `useSharedT()` and formats numbers
and dates with `useFormatters()`, both from `@netpulse/i18n/react`.

```tsx
import { useFormatters, useSharedT } from '@netpulse/i18n/react';

const t = useSharedT();
const format = useFormatters();
t('state.observed.operational');
format.integer(1284);
```

Everything a page passes in is translated by the page: labels, titles, column heads,
descriptions, `aria-label` values. The page takes them from its own dictionary with `useT()`
(client) or `getI18n()` (server). No component takes a message key.

A new component string goes into the fitting shared namespace in English and in German. The
German dictionary is type checked against the English one and must be complete.

## Page structure

### PageHeader

The header line of a page: title, one-line description, actions. It renders the `h1`, so a page
has exactly one.

Import: `@netpulse/ui`

- `title`: the page title.
- `description`: one line that says what the page shows.
- `actions`: buttons at the right end of the title line.
- `meta`: a line under the description, for example `Freshness`, `CoverageLine` or a count.
- `demo`: pass `meta?.demo` of the primary request of the page.

```tsx
<PageHeader
  title={t('routes.nodes.title')}
  description={t('routes.nodes.description')}
  actions={<Button variant="primary">{t('nodes.register')}</Button>}
  demo={meta?.demo}
/>
```

### Section

Opens a part of a page with a hairline rule and the title. Sections structure a page without
boxes. Text and key figures sit directly on the page inside a section.

Import: `@netpulse/ui`

- `title`: the heading.
- `level`: heading level `2`, `3` or `4`. Default `2`.
- `count`: a number next to the title.
- `aside`: right end of the title line, for example a link or a `Freshness`.
- `description`: one sentence under the title.
- `id`: anchor of the section.

```tsx
<Section title={t('overview.incidents')} count={incidents.length} aside={<Link href="/incidents">{t('overview.allIncidents')}</Link>}>
  ...
</Section>
```

### Panel

A surface for tables and figures: one step above the page background, hairline border. It is
not a card for arbitrary content.

Import: `@netpulse/ui`

- `title`: head of the panel. Optional.
- `aside`: right end of the head, for example `Freshness` or a range switch.
- `footer`: bottom line, usually the `CoverageLine` of the aggregate shown.
- `demo`: pass `meta?.demo`.
- `padded`: padding around the content. Default on. Turn it off for tables and charts that go
  edge to edge.
- `busy`: sets `aria-busy` while the content loads.

```tsx
<Panel
  title={t('dns.resolutionTime')}
  aside={<Freshness freshness={meta?.freshness} />}
  footer={<CoverageLine coverage={meta?.coverage} />}
  demo={meta?.demo}
>
  <Stat label={t('dns.median')} value={data?.median_ms} unit="ms" />
</Panel>
```

### DefinitionList

Terms and their values as a real `dl`.

Import: `@netpulse/ui`

- `items`: `{ id?, term, value, note? }[]`. `note` is a small line under the value.
- `variant`: `rows` (term left, value right, hairline between entries), `stacked` (term above
  value) or `columns` (stacked entries in an auto-fitting grid).
- `dense`: less vertical space.

```tsx
<DefinitionList
  variant="stacked"
  items={[
    { id: 'status', term: t('node.status'), value: <NodeStatusText status={node.status} /> },
    { id: 'latency', term: t('node.latency'), value: <Value value={node.latency_ms} unit="ms" /> },
  ]}
/>
```

## Status

### StatusMark and NodeStatusMark

The mark of an observed state or of a node status: shape and color together.

Import: `@netpulse/ui`

- `state` (`StatusMark`): one of the five observed states.
- `status` (`NodeStatusMark`): a node status.
- `size`: `sm`, `md` or `lg`.
- `label`: accessible name. Leave it out when the word stands next to the mark. Set it when the
  mark stands alone.

```tsx
<StatusMark state="degraded" label={t('state.observed.degraded')} />
<NodeStatusMark status="maintenance" size="sm" label={statusLabel} />
```

### StatusText and NodeStatusText

Mark and word of an observed state or node status. The words are fixed and come from the shared
dictionary. This is the default way to show a state.

Import: `@netpulse/ui`

- `state` (`StatusText`) or `status` (`NodeStatusText`).
- `size`: `sm`, `md` or `lg`. Default `md`.
- `capitalize`: starts the word with a capital letter, for headings and line starts.
- `quiet`: dims the word, for secondary table columns.

```tsx
<StatusText state={summary.state} />
<NodeStatusText status={node.status} size="sm" quiet />
```

### SeverityTag

Severity of an incident: five rising bars, as many filled as the level, plus the word.

Import: `@netpulse/ui`

- `severity`: `informational`, `minor`, `moderate`, `major` or `critical`.
- `markOnly`: hides the word and keeps it as the accessible name. For narrow table columns.

```tsx
<SeverityTag severity={incident.severity} />
```

### Freshness

How old the data is: live, delayed, stale or no data, with the age. Each state has its own mark.

Import: `@netpulse/ui`

- `freshness`: `meta.freshness` of the envelope. Missing counts as "no data".
- `compact`: hides the age and shows only mark and word.

```tsx
<Freshness freshness={meta?.freshness} />
```

### CoverageLine

The line that ends every aggregate: nodes, networks and countries behind a number, and the
coverage level when it is limited or insufficient.

Import: `@netpulse/ui`

- `coverage`: `meta.coverage` of the envelope. Without it the line says "no data".
- `quietWhenEnough`: hides the level word when the coverage is enough. Default `true`.

```tsx
<CoverageLine coverage={meta?.coverage} />
```

## Text and values

### Value

A number, typeset: tabular figures, the unit smaller and dimmer than the value, and "no data"
where there is none. Use it in tables, lists and definition lists.

Import: `@netpulse/ui`

- `value`: `number | null | undefined`.
- `unit`: a unit of the API (`ms`, `percent`, `ratio`, `count`, `per_sec`, `bytes`) or
  `integer` (default), `compact`, `decimal`, `duration` (seconds).
- `format`: custom formatting. Wins over `unit`.

```tsx
<Value value={row.latency_ms} unit="ms" />
```

### NoData

What stands in place of a value that is `null`: the words "no data", optionally with the
neutral hatch.

Import: `@netpulse/ui`

- `label`: replaces the words, for example with "insufficient data".
- `hatch`: shows the hatched swatch before the words. For figures and key numbers.

```tsx
{node.as_name ?? <NoData />}
```

### Stat

One key figure: label, value with its unit, optionally the change over 24 hours. The number
rolls to a new value when it changes.

Import: `@netpulse/ui`

- `label`: what the number is.
- `value`: `number | null | undefined`. Missing shows "no data", never 0.
- `unit`: a unit of the API, `integer` (default) or `compact`.
- `format`: custom formatting. Wins over `unit`.
- `change24h`: change as a ratio (`0.023` is +2.3 %). `null` hides it.
- `note`: a second line under the value.
- `noDataLabel`: replaces the words of the "no data" state.
- `size`: `sm`, `md` or `lg`.
- `inline`: label left and value right on one line.

```tsx
<Stat label={t('overview.nodesOnline')} value={data?.nodes_online} change24h={data?.nodes_online_change_24h} />
```

### TimeAgo

A relative time that keeps itself current. The element is a real `time`. The absolute time is
in the title.

Import: `@netpulse/ui`

- `at`: RFC 3339 timestamp. `null` renders "no data".
- `timeZone`: zone of the absolute time, `UTC` (default) or `local`.
- `emptyLabel`: replaces "no data", for example with "never".

```tsx
<TimeAgo at={node.last_heartbeat_at} emptyLabel={t('nodes.never')} />
```

### CountryLabel

A country as its ISO code in mono plus its name in the active locale. There is no flag.

Import: `@netpulse/ui`

- `code`: ISO 3166-1 alpha-2 code. `null` renders "no data".
- `showName`: shows the country name after the code. Default `true`.

```tsx
<CountryLabel code={node.country} />
```

### AsnLabel

An autonomous system: the number in mono, then the name.

Import: `@netpulse/ui`

- `asn`: the number. `null` renders "no data".
- `name`: name of the network.
- `href`: links the label, for example to the network page.

```tsx
<AsnLabel asn={node.asn} name={node.as_name} href={`/networks/${node.asn}`} />
```

### Tag

A short label on a thing: a node tag, a version, a network type. A rectangle with a hairline.
Use it for values that are labels by nature.

Import: `@netpulse/ui`

- `tone`: `neutral` (default), `accent`, `info`, `warn` or `crit`.
- `mono`: technical value.
- `size`: `sm` or `md`.

```tsx
<Tag mono>{node.version}</Tag>
```

### Kbd

A key of the keyboard, for shortcut hints.

Import: `@netpulse/ui`

- `children`: one key.
- `keys`: several keys, pressed together or in a row.

```tsx
<Kbd keys={['Ctrl', 'K']} />
```

### CodeBlock

A block of code or a command in mono, with a copy button.

Import: `@netpulse/ui`

- `code`: the text.
- `language`: small label in the head.
- `title`: title for the head, for example a file name.
- `copy`: copy button. Default `true`.
- `wrap`: wraps long lines instead of scrolling sideways.

```tsx
<CodeBlock language="bash" code={installCommand} />
```

### CopyButton

Copies a value to the clipboard and confirms it with a check mark and a live announcement.

Import: `@netpulse/ui`

- `value`: the text that goes to the clipboard.
- `label`: accessible name. Name the thing that is copied.
- `size`: `sm` (default) or `md`.

```tsx
<CopyButton value={node.public_id} label={t('nodes.copyId')} />
```

## Actions

### Button

The button. One `primary` per view, everything else is `secondary`. `danger` always goes
through a `ConfirmDialog`.

Import: `@netpulse/ui`

- `variant`: `primary`, `secondary`, `outline` (accent outline, once per surface), `ghost`
  (toolbar and inline actions) or `danger`.
- `size`: `sm`, `md` or `lg`.
- `loading`: shows the pulse indicator and blocks presses. The button keeps its width.
- `iconStart`, `iconEnd`: an icon from `lucide-react`.
- `href`: renders a link that looks like a button.
- `fullWidth`: takes the width of its container.
- `onPress`, `isDisabled`, `type`: from React Aria. Use `onPress`, not `onClick`.

```tsx
<Button variant="primary" iconStart={<Plus />} loading={saving} onPress={save}>
  {t('targets.add')}
</Button>
```

### IconButton

A square button with only an icon. Pair it with a `Tooltip` when the meaning is not obvious.

Import: `@netpulse/ui`

- `label`: required accessible name.
- `children`: the icon.
- `size`: `sm`, `md` or `lg`.
- `variant`: `ghost` or `secondary`.
- `active`: marks a toggled-on state.

```tsx
<IconButton label={t('common.close')} onPress={close}>
  <X />
</IconButton>
```

### Link

A link. Internal hrefs go through the app router. External ones open with `rel="noreferrer"`.

Import: `@netpulse/ui`

- `href`: the target.
- `variant`: `inline` (underlined accent link inside text, default), `quiet` (text colored,
  underline on hover, for names in tables) or `plain` (no styling, for composing).
- `mono`: technical value.

```tsx
<Link href={`/nodes/${node.id}`} variant="quiet" mono>{node.name}</Link>
```

## Forms

All fields share the same frame: `label` above (or `aria-label`), `description` below,
`errorMessage` while invalid. A field with an error message counts as invalid. Sizes are `sm`,
`md` and `lg`. Do not use a raw `<input>`, `<textarea>` or `<select>`.

### Input

A single-line text field.

Import: `@netpulse/ui`

- `label` or `aria-label`, `description`, `errorMessage`, `isInvalid`.
- `value`, `defaultValue`, `onChange(value)`.
- `type`: `password` adds a show and hide toggle.
- `iconStart`: icon inside the field before the text.
- `suffix`: text or element after the value, for example a unit.
- `mono`: technical value.
- `clearable`: shows a clear button while the field holds a value.
- `size`, `isRequired`, `isDisabled`, `isReadOnly`, `placeholder`, `name`, `autoComplete`.

```tsx
<Input label={t('targets.host')} value={host} onChange={setHost} mono errorMessage={errors.host} isRequired />
```

### Textarea

A multi-line text field.

Import: `@netpulse/ui`

- Same frame and value props as `Input`.
- `rows`: visible lines.
- `mono`: technical content.

```tsx
<Textarea label={t('nodes.quarantineReason')} value={reason} onChange={setReason} rows={3} />
```

### Select

Picks one of a fixed list of options. For long or remote lists use `Combobox`.

Import: `@netpulse/ui`

- `items`: `{ id, label, description?, icon?, disabled? }[]`.
- `selectedKey`, `defaultSelectedKey`, `onSelectionChange(key)`.
- `placeholder`: defaults to "Select".
- `fullWidth`: takes the width of its container. By default the field is as wide as its content.
- `label` or `aria-label`, `description`, `errorMessage`, `size`, `isRequired`, `isDisabled`,
  `name`.

```tsx
<Select label={t('plans.interval')} items={intervals} selectedKey={interval} onSelectionChange={setInterval} />
```

### Combobox

A text field that filters a list of options: local items or a remote search.

Import: `@netpulse/ui`

- `items`: the options. With `loadItems`, the list shown before the first search.
- `selectedKey`, `defaultSelectedKey`, `onSelectionChange(key | null)`.
- `inputValue`, `onInputChange`.
- `loadItems(query, signal)`: remote search. Called 200 ms after the last keystroke
  (`COMBOBOX_DEBOUNCE_MS`). Pass the signal to the request.
- `allowsCustomValue`: keeps typed text that matches no option.
- `label` or `aria-label`, `description`, `errorMessage`, `size`, `fullWidth`, `placeholder`.

```tsx
<Combobox
  label={t('nodes.network')}
  loadItems={(query, signal) => searchNetworks(query, signal)}
  selectedKey={asn}
  onSelectionChange={setAsn}
/>
```

### Checkbox

A box that is checked, unchecked or partly checked.

Import: `@netpulse/ui`

- `isSelected`, `defaultSelected`, `onChange(selected)`.
- `isIndeterminate`: some, not all. For "select all" over a partial selection.
- `children`: the label. Without it, set `aria-label`.
- `size`: `sm` or `md`.
- `isDisabled`, `isInvalid`, `name`, `value`.

```tsx
<Checkbox isSelected={ipv6} onChange={setIpv6}>{t('targets.ipv6')}</Checkbox>
```

### Switch

Turns one setting on or off. The change applies at once, without a save button.

Import: `@netpulse/ui`

- `isSelected`, `defaultSelected`, `onChange(selected)`.
- `children`: the label. Without it, set `aria-label`.
- `description`: a second line that says what turning it on does.
- `isDisabled`.

```tsx
<Switch isSelected={paused} onChange={setPaused} description={t('nodes.pauseHint')}>
  {t('nodes.pause')}
</Switch>
```

### RadioGroup

Picks one of a few options that are all visible. For more than about five, use `Select`.

Import: `@netpulse/ui`

- `options`: `{ id, label, description?, disabled? }[]`.
- `value`, `defaultValue`, `onChange(value)`.
- `orientation`: `vertical` or `horizontal`.
- `label` or `aria-label`, `description`, `errorMessage`, `isRequired`, `isDisabled`.

```tsx
<RadioGroup label={t('nodes.trustLevel')} options={trustLevels} value={trust} onChange={setTrust} />
```

### SegmentedControl

Switches between a few views of the same data: time range, unit, layer. Exactly one segment is
selected at any time.

Import: `@netpulse/ui`

- `options`: `{ id, label, icon?, disabled? }[]`.
- `value`, `onChange(value)`: always controlled.
- `aria-label`: required. Says what the segments switch.
- `size`: `sm` or `md`.

```tsx
<SegmentedControl aria-label={t('common.timeRange')} options={ranges} value={range} onChange={setRange} />
```

## Overlays

### Tooltip

Explains a control on hover and on keyboard focus. A tooltip never holds information that is
needed to use the page.

Import: `@netpulse/ui`

- `content`: short text.
- `children`: the element it describes. It must take keyboard focus.
- `placement`, `delay`, `isDisabled`.

```tsx
<Tooltip content={t('table.density')}>
  <IconButton label={t('table.density')}><Rows3 /></IconButton>
</Tooltip>
```

### Popover

A small floating panel anchored to its trigger: filters, column pickers, details.

Import: `@netpulse/ui`

- `trigger`: the element that opens it, a `Button` or `IconButton`.
- `children`: the content. As a function it receives `close`.
- `aria-label`: needed when the content has no heading.
- `padded`: inner padding. Turn it off for content that brings its own.
- `width`: fixed width in px.
- `placement`, `isOpen`, `onOpenChange`.

```tsx
<Popover trigger={<Button variant="ghost">{t('nodes.thresholds')}</Button>} aria-label={t('nodes.thresholds')}>
  <DefinitionList items={thresholds} dense />
</Popover>
```

### Menu

A list of actions or options behind a button.

Import: `@netpulse/ui`

- `trigger`: a `Button` or `IconButton`.
- `items`: entries `{ id, label, icon?, kbd?, href?, danger?, disabled?, description?, onAction? }`,
  separators `{ type: 'separator', id }` and sections `{ type: 'section', id, title, items }`.
- `onAction(id)`: called for every activated item, in addition to its own `onAction`.
- `selectionMode`, `selectedKeys`, `onSelectionChange`: turns the items into options with a
  check.
- `aria-label`, `placement`.

`kbd` is a display hint only. The app binds the key itself.

```tsx
<Menu
  aria-label={t('nodes.actions')}
  trigger={<IconButton label={t('nodes.actions')}><Ellipsis /></IconButton>}
  items={[
    { id: 'edit', label: t('common.edit'), icon: <Pencil /> },
    { type: 'separator', id: 'separator' },
    { id: 'revoke', label: t('nodes.revoke'), icon: <Trash2 />, danger: true },
  ]}
  onAction={handleAction}
/>
```

### Dialog

A modal dialog. Focus moves into it, stays inside and returns to where it was. Escape and the
close button close it.

Import: `@netpulse/ui`

- `title`: required.
- `description`: one or two sentences under the title.
- `trigger`: the element that opens the dialog. Or control it with `isOpen` and `onOpenChange`.
- `children`, `footer`: content and actions. As functions they receive `close`. In the footer
  the main action comes last.
- `size`: `sm`, `md` or `lg`.
- `isDismissable`: a click outside closes the dialog. Turn it off when the content would be
  lost.
- `isKeyboardDismissDisabled`: Escape does not close the dialog.
- `hideCloseButton`: for dialogs whose footer already offers "Cancel".

```tsx
<Dialog
  trigger={<Button>{t('targets.add')}</Button>}
  title={t('targets.addTitle')}
  footer={(close) => (
    <>
      <Button onPress={close}>{t('common.cancel')}</Button>
      <Button variant="primary" onPress={() => save().then(close)}>{t('common.save')}</Button>
    </>
  )}
>
  <Input label={t('targets.host')} value={host} onChange={setHost} />
</Dialog>
```

### ConfirmDialog and useConfirm

Asks before an action with consequences. Replaces `confirm()`. A click outside does not close
it. Escape cancels.

Import: `@netpulse/ui`

`useConfirm()` is the short form for handlers that only need a yes or no. It returns a function
that takes `{ title, description?, confirmLabel, cancelLabel?, tone? }` and resolves to a
boolean.

```tsx
const confirm = useConfirm();

async function revoke() {
  const ok = await confirm({
    title: t('nodes.revokeTitle', { name: node.name }),
    description: t('nodes.revokeDescription'),
    confirmLabel: t('nodes.revoke'),
    tone: 'danger',
  });
  if (ok) await revokeNode(node.id);
}
```

`ConfirmDialog` is the controlled form. Use it when the dialog has to stay open while the
action runs or after it failed.

- `isOpen`, `onOpenChange`.
- `title`: the question, naming the object.
- `description` or `children`: what happens on confirm, and whether it can be undone.
- `confirmLabel`: the verb of the action, not "OK".
- `tone`: `danger` for actions that delete or cannot be undone.
- `onConfirm`: with a promise, the confirm button shows loading until it settles. The dialog
  closes when it resolves and stays open when it rejects.
- `errorMessage`: why the last attempt failed.

```tsx
<ConfirmDialog
  isOpen={open}
  onOpenChange={setOpen}
  title={t('nodes.revokeTitle', { name: node.name })}
  confirmLabel={t('nodes.revoke')}
  tone="danger"
  onConfirm={() => revokeNode(node.id)}
  errorMessage={error}
/>
```

### Drawer

A panel that slides in from the edge and keeps the page behind it in view: the details of a
table row, a longer form. It is modal like a dialog.

Import: `@netpulse/ui`

- `isOpen`, `onOpenChange`: always controlled.
- `title`, `description`.
- `children`, `footer`: as functions they receive `close`.
- `size`: `sm`, `md` or `lg`. Full width below 640 px.
- `side`: `right` (default) or `left`.
- `isDismissable`.

```tsx
<Drawer isOpen={selected !== null} onOpenChange={(open) => !open && setSelected(null)} title={selected?.name ?? ''}>
  <DefinitionList variant="stacked" items={details} />
</Drawer>
```

### CommandPalette

The global search: type to filter pages and actions, and to search the platform. Arrow keys
move, Enter opens, Escape closes.

Import: `@netpulse/ui`

- `isOpen`, `onOpenChange`.
- `sections`: local sections `{ id, title, items }`. Items are
  `{ id, label, detail?, icon?, href?, onSelect?, keywords? }`. Filtered by the typed text.
- `search(query, signal)`: remote search. Called 200 ms after the last keystroke
  (`COMMAND_PALETTE_DEBOUNCE_MS`). Its sections follow the local ones.
- `onNavigate(href)`: the apps pass `router.push`.
- `placeholder`.

`useCommandPaletteShortcut(onOpen)` binds Ctrl+K and Cmd+K for as long as the calling component
is mounted.

```tsx
const [open, setOpen] = useState(false);
useCommandPaletteShortcut(() => setOpen(true));

<CommandPalette isOpen={open} onOpenChange={setOpen} sections={pages} search={searchPlatform} onNavigate={router.push} />
```

## Navigation

### Tabs

Divides a detail view into sections of which one is visible.

Import: `@netpulse/ui`

- `items`: `{ id, label, count?, href?, disabled? }[]`. A `count` of `0` is shown, a missing
  count is not. `href` makes the tab a link to a route.
- `selectedKey`, `defaultSelectedKey`, `onSelectionChange(key)`.
- `aria-label`: required. Says what the tabs divide.
- `children(key)`: renders the panel of the selected tab.

```tsx
<Tabs aria-label={t('node.details')} items={tabs} defaultSelectedKey="summary">
  {(key) => <NodeTabPanel tab={key} node={node} />}
</Tabs>
```

Known issue: without `children` the selected tab has an `aria-controls` that points at no
element. Until that is fixed in the component, pass `children` also for tabs that link to
routes.

### Sidebar

Grouped navigation of the operations center, collapsible to icons only.

Import: `@netpulse/ui`

- `groups`: `{ id, title?, items }[]`. Items are `{ id, label, href, icon?, badge? }`.
- `currentPath`: pathname of the current route. The entry with the longest matching href is
  active.
- `header`, `footer`: nodes or functions that receive the collapsed state.
- `collapsed`, `onCollapsedChange`.
- `onNavigate`: called after an entry was activated, for example to close a mobile overlay.

`findActiveHref(hrefs, currentPath)` is the rule behind the active entry. Use it when another
navigation has to agree with the sidebar.

```tsx
<Sidebar
  groups={groups}
  currentPath={pathname}
  header={(collapsed) => <Logo name={brandName} markOnly={collapsed} href="/" />}
  collapsed={collapsed}
  onCollapsedChange={setCollapsed}
/>
```

### TopBar

The bar above the content of the operations center. A header landmark with three slots.

Import: `@netpulse/ui`

- `start`: menu button on small screens, page context.
- `center`: the global search trigger.
- `end`: platform state, locale switch, account menu.

```tsx
<TopBar start={<MenuButton />} center={<SearchTrigger />} end={<LocaleSwitch onChange={changeLocale} />} />
```

### LocaleSwitch

Switches the interface language. The locales are shown as their codes, the full names are the
accessible names.

Import: `@netpulse/ui`

- `onChange(locale)`: the app stores the locale (`writeLocaleCookie` from `@netpulse/i18n`) and
  refreshes the route.

```tsx
<LocaleSwitch
  onChange={(locale) => {
    writeLocaleCookie(locale);
    router.refresh();
  }}
/>
```

### Logo and PulseMark

`Logo` is the wordmark: the pulse mark and the configured brand name. The name is never
hard-coded. `PulseMark` is the mark alone. It is also the sign for "live".

Import: `@netpulse/ui`

`Logo`:

- `name`: the configured brand name (`NETPULSE_BRAND_NAME`).
- `size`: `sm`, `md` or `lg`.
- `href`: links the logo.
- `markOnly`: only the mark. The name stays as accessible text.
- `suffix`: a word after the name in a quieter weight.

`PulseMark`:

- `size`: edge length in px. Default 20.
- `label`: accessible name. Leave it out when the mark is decorative.
- `quiet`: text color instead of the accent.

```tsx
<Logo name={brandName} suffix={t('ui.operations')} href="/" />
```

## Table

### DataTable

The table of the operations center and of the public lists: virtualized rows, sticky head,
sorting, selection with bulk actions, column picker, resizable columns, density. It is a grid:
arrow keys, Home, End, Page Up and Page Down move the row focus, Space selects, Enter runs the
row action.

Import: `@netpulse/ui`

Columns (`DataTableColumn<T>`):

- `id`, `header`: the id and the translated head.
- `accessor(row)`: the value. Used for client-side sorting and, without `cell`, as the cell
  text.
- `cell(row)`: custom rendering.
- `align`: `end` for numbers.
- `mono`: technical values.
- `width`, `minWidth`, `maxWidth`: pixels. The last visible column takes the remaining width.
- `sortable`, `sortKey`: `sortKey` is the field name reported in the sort. It defaults to `id`.
- `hideable`, `defaultHidden`, `resizable`.

Props:

- `columns`: keep the array stable (module constant or `useMemo`).
- `rows`: keep the array stable between changes. No `data ?? []` in the JSX.
- `getRowId(row)`: a stable id of the record, not its index.
- `aria-label`: required.
- `sort`, `defaultSort`, `onSortChange`: `{ id, desc } | null`.
- `manualSorting`: the server sorts, the table only reports the change.
- `selectable`, `selectedIds`, `onSelectionChange`, `bulkActions(selectedIds, clear)`.
- `columnVisibility`, `onColumnVisibilityChange`.
- `storageKey`: persists visibility, widths and density in localStorage.
- `dense`, `defaultDense`, `onDenseChange`.
- `toolbar`: left side of the toolbar, usually a `FilterBar`. `toolbarEnd`: right side.
  `hideToolbar`.
- `loading`: skeleton rows on the first load. `loadingMore`.
- `error`, `onRetry`: the `Problem` of the failed request and the retry handler.
- `emptyTitle`, `emptyDescription`, `emptyAction`.
- `hasMore`, `onLoadMore`: infinite loading.
- `totalRows`: rows on the server, when known.
- `height`: height of the scroll container. Default: as high as the content, at most 70vh.
- `rowHref(row)`: makes the first visible data cell a link.
- `onRowAction(row)`: Enter on a focused row, double click.
- `demo`: pass `meta?.demo`.
- `footer`: below the rows, usually a `Pagination`.

```tsx
const COLUMNS: DataTableColumn<Node>[] = [
  { id: 'name', header: 'Node', accessor: (row) => row.name, mono: true, sortable: true },
  { id: 'status', header: 'Status', accessor: (row) => row.status, cell: (row) => <NodeStatusText status={row.status} /> },
  { id: 'latency', header: 'Median latency', accessor: (row) => row.latency_ms, cell: (row) => <Value value={row.latency_ms} unit="ms" />, align: 'end', sortable: true },
];

<DataTable
  aria-label={t('nodes.list')}
  columns={COLUMNS}
  rows={rows}
  getRowId={(row) => row.id}
  loading={isLoading}
  error={error?.problem}
  onRetry={refetch}
  demo={meta?.demo}
/>
```

The snippet shows English heads for brevity. In a page the heads come from the dictionary, so
build the columns with `useMemo` over `t`.

### Pagination

The compact pager under a table: range, previous, next, optional page size.

Import: `@netpulse/ui`

- `page`: 1-based.
- `pageSize`.
- `total`: rows over all pages. `null` for cursor lists.
- `hasNext`: for lists without a total.
- `onPageChange(page)`.
- `pageSizeOptions`, `onPageSizeChange(size)`: together they show the page size select. The
  parent also decides what happens to the page, usually back to 1.
- `aria-label`: name the list when a view has more than one pager.

```tsx
<Pagination page={page} pageSize={50} total={meta?.total ?? null} onPageChange={setPage} />
```

### FilterBar

The filters of a list: an optional search field, one chip per active filter, "Add filter" and
"Clear all". Everything is controlled. The parent keeps the value, usually in the URL.

Import: `@netpulse/ui`

- `filters`: `{ id, label, options, multiple? }[]`. Options are `{ id, label, icon? }`. Several
  values of one filter are combined with "or".
- `value`, `onChange`: selected option ids by filter id.
- `search`, `onSearchChange(query)`: passing `onSearchChange` shows the search field. It is
  called 250 ms after the last key, and at once on Enter.
- `searchPlaceholder`.
- `children`: extra controls at the end, for example a time range.

```tsx
<FilterBar filters={filters} value={active} onChange={setActive} search={query} onSearchChange={setQuery} />
```

### toCsv and downloadText

`toCsv(columns, rows)` serializes rows as CSV after RFC 4180. Text that starts with `=`, `+`,
`-` or `@` gets a leading single quote, so a spreadsheet does not run it as a formula.
`downloadText(filename, text, mime?)` offers text as a file download.

Import: `@netpulse/ui`

```tsx
const csv = toCsv(
  [
    { id: 'name', header: 'Node', value: (row) => row.name },
    { id: 'latency_ms', header: 'Median latency (ms)', value: (row) => row.latency_ms },
  ],
  rows,
);
downloadText('nodes.csv', csv);
```

## Charts

All charts come from `@netpulse/ui/charts`. They share these rules: `aria-label` names the
chart, `null` is "no data" and is drawn as a gap or a hatch, units are stated once, and colors
come from the tokens. Pass the arrays of the API response as they are. Do not build new arrays
on every render.

### Sparkline

A word-sized line for a table cell or next to a figure. No axes, no interaction. The value it
belongs to is written next to it.

- `points`: numbers or points with a time. `null` breaks the line.
- `width`, `height`: default 96 by 24.
- `tone`: `neutral` (default), `accent`, `warn` or `crit`. Use `warn` and `crit` only when the
  row is in that state.
- `min`, `max`: fixed ends of the value scale.
- `showLast`: marks the last point with a dot.
- `aria-label`: without it the sparkline is decoration.

```tsx
<Sparkline points={row.trend} />
```

### TimeSeriesChart

Time series on a shared time axis. One crosshair, one tooltip that lists every series at the
hovered time.

- `series`: the series of the API response. A chart has at most two y axes: the first unit goes
  left, the second right. Series of a third unit are not drawn. Up to eight series get their
  own color.
- `annotations`: incidents as shaded ranges.
- `aria-label`: required.
- `title`, `height` (default 240), `legend`.
- `showNoDataBand`: hatched band where every visible series is `null`.
- `timeZone`, `defaultTimeZone`, `onTimeZoneChange`, `showTimeZoneToggle`: `utc` or `local`.
- `yMin`, `yMax`: fixed ends of the left axis.
- `onRangeSelect(from, to)`: dragging selects a time range. Without it, dragging zooms.
- `loading`: without data a skeleton, with data the last render stays, dimmed.
- `demo`: pass `meta?.demo`.

```tsx
<TimeSeriesChart
  aria-label={t('dns.resolutionTimeChart')}
  series={data.series}
  annotations={data.annotations}
  showNoDataBand
  demo={meta?.demo}
/>
```

### PercentileBand

The spread of a value over time: the band from p5 to p95 and the median as a line.

- `points`: `{ t, p5, p50, p95 }[]`. `null` breaks band and median.
- `unit`: required.
- `aria-label`: required.
- `height` (default 160), `timeZone`.

```tsx
<PercentileBand aria-label={t('dns.spread')} points={data.points} unit="ms" />
```

### Histogram

Distribution of a measured value. Hover or focus on a bin shows its range and count.

- `bins`: `{ from, to, count }[]` in ascending order.
- `unit`: unit of the bin edges.
- `markers`: `{ value, label }[]`, thin vertical rules, for example p50 and p95.
- `aria-label`: required.
- `height` (default 160).

```tsx
<Histogram aria-label={t('dns.distribution')} bins={data.bins} unit="ms" markers={[{ value: data.p50, label: 'p50' }]} />
```

### BarList

Ranked horizontal bars as a real list. All bars share one color. Their length is the only
encoding. The list does not sort.

- `items`: `{ id, label, value, href?, detail? }[]`. A `null` value shows the hatch and the
  words.
- `unit`, `formatValue`.
- `max`: value of a full bar. Default: the largest value.
- `limit`: shows the first n items and says how many more there are.
- `aria-label`: required.

```tsx
<BarList aria-label={t('networks.byNodes')} items={items} limit={10} />
```

### Heatmap

Values on two axes, colored on the sequential ramp in six steps. One tab stop, the arrow keys
move between cells.

- `rows`, `columns`: `{ id, label }[]`.
- `cells`: rows by columns. `null` is hatched, never the lowest step.
- `unit`, `formatValue`.
- `min`, `max`: ends of the color scale.
- `cellSize`: edge of a cell in px. Default 24. The grid does not scroll.
- `showValues`: prints the value into each cell.
- `legend`: default `true`.
- `aria-label`: required.

```tsx
<Heatmap aria-label={t('latency.byHour')} rows={nodes} columns={hours} cells={matrix} unit="ms" />
```

## Community

### Distinction and DistinctionList

A distinction of a contributor, shown as a small insignia: a line mark inside a thin ring, the
name, the grade as a Roman numeral, the date. One color, no fill.

Import: `@netpulse/ui`

`Distinction`:

- `name`: already translated.
- `category`: picks the mark.
- `grade`: 1 to 3 for graded distinctions.
- `limited`: double outline for limited distinctions.
- `awardedAt`: RFC 3339 time. Shown at `md` and `lg`.
- `description`: the criteria in one sentence. Shown at `lg`.
- `locked`: not earned yet.
- `size`: `sm`, `md` or `lg`.

`DistinctionList` takes `items` (the props of `Distinction` plus `id`), `size`, `emptyLabel`
and `aria-label`.

```tsx
<Distinction name={name} category="uptime" grade={2} awardedAt={award.awarded_at} />
```

### AwardList

The awards of a contributor as a `DistinctionList`, with translated names. This is the form the
pages use.

Import: `@netpulse/ui`

- `awards`: the awards as the API returns them.
- `definitions`: the catalog (`GET /api/v1/community/achievements`). Gives each award its
  category, its criteria and whether it is limited.
- `size`, `emptyLabel`, `aria-label`.

`useAchievementName()` returns a function `(key, fallback?)` that gives the name of a
distinction in the active language.

```tsx
<AwardList awards={contributor.awards} definitions={catalog} />
```

### ScoreBreakdown

How a contribution score comes about: one bar cut into the components, then every component
with its points, its maximum and the sentence that explains the value. A score is only shown
with its parts.

Import: `@netpulse/ui`

- `components`: the components of a contribution score.
- `score`: the total. `null` shows "no data".
- `maxScore`: upper end of the scale. Default 1000.
- `eligible`, `notEligibleReason`: while the contributor is not ranked, the reason is shown
  instead of a total.
- `compact`: only the bar with labels and points.

```tsx
<ScoreBreakdown components={score.components} score={score.total} />
```

### NeedLevel

The need for coverage at a place or in a network. Four squares, as many filled as the level,
plus the word. It has no status color: a gap in coverage is not an outage.

Import: `@netpulse/ui`

- `level`: `none`, `low`, `medium`, `high` or `critical`.
- `markOnly`: hides the word.

```tsx
<NeedLevel level={region.need} />
```

## Feedback and states

### Banner

A message inside the page: above a table, at the top of a form, in a section. For feedback on
an action use a toast.

Import: `@netpulse/ui`

- `tone`: `neutral` (default), `info`, `ok`, `warn` or `crit`.
- `title`: one short line.
- `children`: what is the case, since when, what the reader can do.
- `actions`: buttons or links on the right.
- `onDismiss`: shows a dismiss button. Leave it out for messages that stay until their cause is
  gone.

```tsx
<Banner tone="warn" title={t('ingest.delayedTitle')}>{t('ingest.delayedText')}</Banner>
```

### toast

Feedback on an action. Replaces `alert()`. Usable anywhere on the client.

Import: `@netpulse/ui`

- `toast.ok(title, description?)`, `toast.error(title, description?)`.
- `toast.show({ title, description?, tone?, timeout?, action? })`: returns the id.
- `toast.dismiss(id)`.
- A toast leaves after 6 seconds (`TOAST_TIMEOUT_MS`). Errors stay until dismissed. `timeout: 0`
  keeps any toast until dismissed.
- `useToast()` returns the same object, for code that prefers a hook.

```tsx
toast.ok(t('targets.saved'));
toast.error(t('targets.saveFailed'), error.problem.detail);
```

### EmptyState

Shown where a list or panel has loaded and holds nothing. Not an error, not "no data".

Import: `@netpulse/ui`

- `title`: say what is empty.
- `description`: one sentence on why, or what would make something appear.
- `action`: a `Button` or `Link`.
- `compact`: less padding.

```tsx
<EmptyState title={t('incidents.noneOpen')} description={t('incidents.noneOpenText')} />
```

### ErrorState

Shown where a request failed. Says what failed and offers the next step.

Import: `@netpulse/ui`

- `problem`: the problem document of the failed request (`ApiError.problem`). Its `detail` is
  shown as the explanation.
- `title`, `description`: override the derived text.
- `onRetry`: shows a "Try again" button.
- `action`: replaces the retry button.
- `compact`.

```tsx
<ErrorState problem={error.problem} onRetry={refetch} />
```

### Skeleton

Placeholder with the size of the content that is loading, so nothing jumps when it arrives. It
is hidden from assistive technology. Put `aria-busy` on the region that loads.

Import: `@netpulse/ui`

- `variant`: `text` (one line of the current font size) or `block` (a rectangle).
- `width`, `height`: CSS length or px number.

```tsx
<Skeleton variant="block" height={160} />
```

### DemoBanner and DemoTag

See [Demo data is labelled](#demo-data-is-labelled). Both take only `className`.

Import: `@netpulse/ui`

```tsx
{meta?.demo ? <DemoTag /> : null}
```

## Sign-in

### SignInForm

Sign-in in two steps, the same in both apps. The form does not talk to the API. The app passes
the handlers and the problem of the last attempt. The first field takes the focus when the form
mounts.

Import: `@netpulse/ui`

- `step`: `credentials` (email and password) or `mfa` (the six-digit code).
- `onCredentials(email, password)`, `onCode(code)`.
- `pending`: true while a request runs.
- `problem`: the problem of the failed request.
- `onBack`: leaves the code step.
- `hint`: a note above the fields.

```tsx
<SignInForm step={step} onCredentials={signIn} onCode={verify} pending={pending} problem={problem} />
```

## Helpers

Import: `@netpulse/ui`

| Export | Use |
|---|---|
| `cx(...values)` | Joins class names, skips falsy values |
| `readToken(name, element?)` | Reads a token at run time, for canvas drawing |
| `readTokens(names, element?)` | Reads several tokens at once |
| `CHART_SERIES_TOKENS` | The eight categorical series tokens in their fixed order |
| `SEQUENTIAL_TOKENS` | The six tokens of the sequential ramp, dark to bright |
| `usePrefersReducedMotion()` | True when the reader asked for less motion |
| `isExternalHref(href)` | True for links that leave the app |
| `RouterLink` | An anchor through the configured link component. Building block for components that navigate |
| `LinkProvider`, `useLinkComponent()` | The link component of the app. `UiProvider` sets it |
| `PULSE_MARK_PATH` | Path of the pulse mark on a 24 by 24 grid, shared with the icon generator |

`readToken` returns an empty string on the server. Call it in an effect or an event handler.

## Adding a component

1. Read this file and `packages/ui/src` first. Most needs are a prop of an existing component.
2. Create the folder `packages/ui/src/components/<Name>/` with `<Name>.tsx` and
   `<Name>.module.css`. Charts go to `packages/ui/src/charts/`.
3. Style with tokens only. No hex or `rgb()` literals, no Tailwind, no CSS-in-JS. A new color or
   size is a new token in `tokens.css` and a line in `docs/design/concept.md`.
4. A state is never carried by color alone. Give it a shape or a word. Respect
   `prefers-reduced-motion`.
5. Take `number | null | undefined` where a value can be missing and render `NoData`.
6. Component strings go into a shared namespace of `packages/i18n`, in English and German. Read
   them with `useSharedT()`. Text that the page knows is a prop.
7. Export the `Props` interface and document every prop that is not obvious with one line.
8. Export the component from the barrel: `display.ts`, `controls.ts` or `table.ts` in
   `packages/ui/src`, or `charts/index.ts`.
9. Add a test next to the component (`<Name>.test.tsx`).
10. Add it to `/dev/ui`: an entry in the fitting file under
    `apps/admin/src/app/dev/ui/sections/`, with every state that a page can reach. The contents
    list follows from that entry.
11. Add it to this file: purpose, import, important props, minimal use.

A component that only one app needs stays in that app. It moves to `packages/ui` when the second
app needs it.

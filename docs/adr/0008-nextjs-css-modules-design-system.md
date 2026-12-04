# ADR 0008: Next.js with CSS Modules and an own design system

Status: accepted

## Context

There are two web applications. `apps/web` is the public observatory with the contributor
area. `apps/admin` is the operations center. They share components, charts, the globe and the
typed API client.

Requirements that drive the choice:

- Public pages (incidents, countries, networks, the Join page) must be readable without
  JavaScript having run, must have real URLs and titles, and are available in English and
  German.
- The operations center is dense: virtualized tables, filters, keyboard use.
- The design concept (`../design/concept.md`) describes a specific, restrained look and lists
  what it does not want: card grids, glass, gradients, pills. A generic component library
  brings exactly that default look.
- Session cookies must be first-party for both applications.

## Decision

- Next.js with the App Router and TypeScript in strict mode for both applications. Both proxy
  `/api/*` to the server, so the browser talks to one origin.
- Styling with CSS Modules and design tokens as CSS custom properties
  (`packages/ui/src/tokens.css`). No utility CSS framework.
- An own design system in `packages/ui`: the primitives, tables and charts listed in the design
  concept. Colours and spacing come from tokens only.

At the time of writing the package under construction builds its interactive primitives on a
headless accessibility library and draws charts with a small canvas chart library. Those are
implementation choices of the design system workstream, not part of this decision.

## Alternatives considered

**A utility CSS framework.** Fast to write, consistent spacing. Rejected: the styling would live
in class lists inside markup, the token vocabulary would be the framework's and not the
design's, and the documented look depends on a small set of deliberate values, not on a large
set of available ones.

**A ready component library with its own visual language.** Many components on day one.
Rejected: the result looks like that library, and bending it to the concept means overriding
most of it. A table that meets the density and virtualization needs of the operations center
would have to be built anyway.

**A client-rendered single page application** (a bundler plus React, no server rendering).
Simpler deployment: static files. Rejected for the public site because incident and country
pages need server rendering for readers, search engines and link previews. It would have been
enough for the operations center. Using one framework for both keeps one way of doing routing,
data loading and the API proxy.

**CSS in JS.** Styles next to components with full use of TypeScript. Rejected: a runtime cost
and friction with server components, for nothing that CSS Modules with custom properties do not
already provide here.

## Consequences

Good:

- The look is the project's own and is defined in one place.
- CSS Modules are scoped per file and are supported by the framework without configuration.
- Tokens make a theme change a change of values.
- Both applications share one component set and one API client with the contract types.

Costs and risks:

- A design system is a product of its own. About fifty components have to be built, documented
  and kept accessible. Dialogs, comboboxes, menus and a virtualized table are hard to get
  right.
- Two Node.js processes join the deployment, each with its own image and health check
  (`../operations/deployment.md`).
- The API proxy inside Next.js carries every browser request, including long-lived event
  streams. At scale the reverse proxy should route `/api/*` straight to the server
  (`../architecture/scalability.md`, bottleneck 11).
- Server rendering means the web application needs the API at render time. A slow API makes
  slow pages unless caching and loading states are designed per page.
- The framework moves fast. Major upgrades are recurring work.
- No utility classes means every spacing decision is written out. Consistency depends on using
  the tokens, which needs a lint rule against raw colour and pixel values.

## When to revisit

If the public site becomes mostly static content, static export for those routes would remove
one Node.js process. If the design system cannot keep up with the applications, adopt more of
the headless library rather than a styled one.

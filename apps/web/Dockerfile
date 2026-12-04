# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# netpulse-web: the public website. The build context is the repository root,
# because the app is part of the pnpm workspace:
#   docker build -f apps/web/Dockerfile -t netpulse-web .
#
# apps/admin/Dockerfile is the same file for the operations center. Change both.
#
# Build arguments (fixed in the image, a different value needs a new build):
#   NEXT_PUBLIC_NETPULSE_DEMO   "1" builds the labelled demo with fixtures and no
#                               API. Empty (default) for every real installation.
#   NETPULSE_API_INTERNAL_URL   default for the /api rewrite of next.config.ts.
#                               The value at run time wins (src/proxy.ts).
#
# Run time variables: NETPULSE_API_INTERNAL_URL, NETPULSE_PUBLIC_URL,
# NETPULSE_ADMIN_URL, NETPULSE_API_URL, NETPULSE_BRAND_NAME,
# NETPULSE_DEFAULT_LOCALE, NETPULSE_SECURITY_CONTACT, NETPULSE_SECURITY_POLICY_URL
# (docs/operations/deployment.md, "Applications").

# Debian, not Alpine: the final image is distroless Debian 12, and native
# modules traced into the standalone output (sharp) must match its libc.
FROM node:24-bookworm-slim@sha256:f3690d9da7fcdea20facb2f14f08cbd0f6e442164d8b4bae44f11e850597b48f AS base
ENV CI=true \
    NEXT_TELEMETRY_DISABLED=1 \
    COREPACK_ENABLE_DOWNLOAD_PROMPT=0 \
    COREPACK_HOME=/corepack
WORKDIR /repo
# pnpm in the version of "packageManager" in package.json.
COPY package.json ./
RUN corepack enable && corepack install

# Only the package.json files of the workspace. The install layer below then
# stays cached until a dependency changes, not on every source change.
FROM base AS manifests
WORKDIR /src
COPY apps apps
COPY packages packages
COPY tests tests
RUN find . -type f ! -name package.json -delete && find . -type d -empty -delete

FROM base AS build
COPY pnpm-lock.yaml pnpm-workspace.yaml .npmrc ./
COPY --from=manifests /src/ ./
# The app, the workspace packages it uses, and the root (TypeScript and the
# type packages that next build needs for its type check).
RUN --mount=type=cache,id=netpulse-pnpm-store,target=/pnpm/store \
    pnpm install --frozen-lockfile --store-dir /pnpm/store --filter "@netpulse/web..." --filter netpulse

COPY tsconfig.base.json ./
COPY packages packages
COPY apps/web apps/web
# The first install ran without the sources, so pnpm could not link the
# commands of workspace packages (netpulse-globe-assets). Linking again
# reads only the store and downloads nothing.
RUN --mount=type=cache,id=netpulse-pnpm-store,target=/pnpm/store \
    pnpm install --frozen-lockfile --offline --store-dir /pnpm/store --filter "@netpulse/web..." --filter netpulse

ARG NEXT_PUBLIC_NETPULSE_DEMO=
ARG NETPULSE_API_INTERNAL_URL=http://server:8080
ENV NEXT_PUBLIC_NETPULSE_DEMO=${NEXT_PUBLIC_NETPULSE_DEMO} \
    NETPULSE_API_INTERNAL_URL=${NETPULSE_API_INTERNAL_URL}
RUN pnpm --filter @netpulse/web build

# /out/app: server.js with the traced node_modules, owned by root and read
# only for the app. /out/next: the .next directory, which Next.js writes its
# cache into, owned by the app user in the final image.
RUN mkdir -p apps/web/public /out \
 && cp -a apps/web/.next/standalone /out/app \
 && mv /out/app/apps/web/.next /out/next \
 && cp -a apps/web/.next/static /out/next/static \
 && cp -a apps/web/public /out/app/apps/web/public

# Node.js without shell or package manager, running as an unprivileged user.
FROM gcr.io/distroless/nodejs24-debian12:nonroot@sha256:14d42e2511532589a7c7e01a753667a74fcc96266e137e8125006b87b0c32d0a
WORKDIR /app
ENV NODE_ENV=production \
    NEXT_TELEMETRY_DISABLED=1 \
    HOSTNAME=0.0.0.0 \
    PORT=3000 \
    NETPULSE_API_INTERNAL_URL=http://server:8080
COPY --from=build /out/app/ ./
COPY --from=build --chown=nonroot:nonroot /out/next/ ./apps/web/.next/
USER nonroot:nonroot
EXPOSE 3000
# The image has no curl or wget: Node.js asks /healthz itself.
HEALTHCHECK --interval=10s --timeout=4s --start-period=20s --retries=3 \
  CMD ["/nodejs/bin/node", "-e", "fetch('http://127.0.0.1:'+(process.env.PORT||3000)+'/healthz',{signal:AbortSignal.timeout(3000)}).then(r=>process.exit(r.ok?0:1),()=>process.exit(1))"]
CMD ["apps/web/server.js"]

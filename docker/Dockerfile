# CoyoteDB node image: `coyote` plus the pinned PostgreSQL 18 build, on
# Debian 13 slim. One image for data nodes and witnesses. Design: D46 in
# docs/DECISIONS.md; how to run it: docker/README.md.
#
# Build from the repository root (the context must be the root):
#
#   docker build -f docker/Dockerfile -t coyotedb/coyote:local .
#   docker buildx build -f docker/Dockerfile --platform linux/amd64,linux/arm64 .
#
# With BuildKit (Docker Desktop, Docker CE) the Go and PostgreSQL stages run
# natively on the build machine and only the last stage runs as the target
# processor. The classic builder (Ubuntu's docker.io without docker-buildx)
# has no BUILDPLATFORM/TARGETARCH; it then builds for the machine it runs on.

# Base images, pinned by digest (checked 2026-11-25 with
# scripts/security-check.sh, which says when they move; the Node image
# 2026-12-03). Update tag and digest together.
ARG GO_IMAGE=golang:1.27.4-trixie@sha256:0265811751813d84b20ece57dc7af6c2f9832595c5e8dc3d138f05aca9f9bf28
ARG NODE_IMAGE=node:22.23.5-trixie-slim@sha256:f0960f8dc047f358e3fb428f36ccba21732194fa5f0cac849f401e63e62fb9e6
ARG BASE_IMAGE=debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

# ---- 0. The control panel, built from source (D86) ----------------------
# Never taken from the build machine's dashboard/dist: that folder is not
# in git, so a build from a clean checkout or `git archive` had none, and
# 0.3.1 shipped without the panel. Built on the build machine (the output
# is the same for every processor); `npm ci` installs exactly
# package-lock.json. The Go stage below builds with -tags release, which
# does not compile without dist/index.html and dist/assets.
FROM --platform=${BUILDPLATFORM:-linux/amd64} ${NODE_IMAGE} AS dashboard
WORKDIR /src/dashboard
# scripts/ first: npm ci runs its postinstall (scripts/go-ignore.mjs).
COPY dashboard/package.json dashboard/package-lock.json ./
COPY dashboard/scripts ./scripts
RUN npm ci --no-audit --no-fund
# Named paths only: the classic builder (no BuildKit) ignores
# Dockerfile.dockerignore, and a node_modules or dist from the build
# machine must never reach this stage.
COPY dashboard/index.html dashboard/tsconfig.json dashboard/vite.config.ts dashboard/playwright.config.ts ./
COPY dashboard/src ./src
COPY dashboard/public ./public
COPY dashboard/tests ./tests
COPY dashboard/mock ./mock
RUN npm run build \
 && test -s dist/index.html \
 && grep -q '<script type="module"[^>]* src="/assets/index-[^"]*\.js"' dist/index.html

# ---- 1. coyote and pgfetch, cross-compiled on the build machine --------
FROM --platform=${BUILDPLATFORM:-linux/amd64} ${GO_IMAGE} AS build
ARG TARGETARCH
ARG COYOTE_VERSION=dev
# The image the program's Docker join commands name: a release sets its own
# version tag (coyotedb/coyote:0.1.0) so every computer runs the same build.
ARG COYOTE_IMAGE=coyotedb/coyote:edge
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY dashboard/*.go ./dashboard/
COPY --from=dashboard /src/dashboard/dist ./dashboard/dist
COPY docker/pgfetch ./docker/pgfetch
# No cgo anywhere in coyote: one static binary, no libc dependency.
# A release version (digits and dots only, like 0.3.2) must name its own
# image, or its join commands would send new computers to another build.
# -tags release (D86): coyote does not compile without the built panel.
RUN case "$COYOTE_VERSION" in \
      *[!0-9.]*|"") ;; \
      *) [ "$COYOTE_IMAGE" = "coyotedb/coyote:$COYOTE_VERSION" ] \
           || { echo "COYOTE_VERSION=$COYOTE_VERSION needs COYOTE_IMAGE=coyotedb/coyote:$COYOTE_VERSION (got $COYOTE_IMAGE)"; exit 1; } ;; \
    esac \
 && arch="${TARGETARCH:-$(go env GOARCH)}" \
 && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -tags release \
      -ldflags "-s -w -X main.version=${COYOTE_VERSION} -X coyotedb.com/coyote/internal/brand.DockerImage=${COYOTE_IMAGE}" -o /out/coyote ./cmd/coyote \
 && go build -trimpath -o /out/pgfetch ./docker/pgfetch \
 && echo "$arch" > /out/arch

# ---- 2. PostgreSQL, fetched and verified by coyote's own code ----------
# pgfetch runs on the build machine and fetches the archive for the TARGET
# processor, checked against the sha256 pinned in internal/pg/version.go.
# Extensions (pgvector, D53): the archives in docker/extensions (built by
# scripts/extensions, checked against the sha256 pinned in
# internal/pg/ext.go) are installed into the same tree; with none there the
# image has no pgvector and pgfetch says so.
FROM build AS postgres
COPY docker/extensions /ext
RUN /out/pgfetch -arch "$(cat /out/arch)" -cache /out/pg -extensions-from /ext > /out/pg-root \
 && ln -s "$(basename "$(cat /out/pg-root)")" /out/pg/current \
 && rm -f /out/pg/.lock

# ---- 3. The image ------------------------------------------------------
FROM ${BASE_IMAGE}
ARG COYOTE_VERSION=dev

# tini is PID 1: it forwards `docker stop`'s SIGTERM to coyote and reaps
# processes that lose their parent (Postgres children of a killed
# postmaster, a watchdog outliving its agent). The PostgreSQL build needs
# nothing else from the system (checked with ldd, D46).
# hadolint ignore=DL3008
RUN apt-get update \
 && apt-get install -y --no-install-recommends tini \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 10001 coyote \
 && useradd --system --uid 10001 --gid coyote --home-dir /data --no-create-home \
      --shell /usr/sbin/nologin coyote \
 && mkdir -p /data /invites \
 && chown coyote:coyote /data /invites \
 && chmod 0700 /data /invites

# /invites: only for docker-compose.yml, which hands each joining node its
# one-time invite code through a small shared volume mounted there.

COPY --from=build /out/coyote /usr/local/bin/coyote
# Root-owned and read-only for the coyote user: the program files cannot be
# changed by the database. coyote only reads them (it re-checks sizes on
# every start and every file's sha256 after a crash).
COPY --from=postgres /out/pg /opt/coyote/pg
# The licence and the third-party notices travel with the program.
COPY LICENSE NOTICE /usr/share/doc/coyote/
# The PostgreSQL build must need nothing the image lacks (D46). A new build
# can start to depend on a system library (the 18.6.0 build needed
# libgssapi_krb5, libxml2, libreadline and more; 18.7.0 needs none): fail
# here, not at the first initdb on someone's machine.
RUN missing="$(for f in /opt/coyote/pg/current/bin/* /opt/coyote/pg/current/lib/*.so*; do ldd "$f" 2>/dev/null | grep 'not found'; done | sort -u)" \
 && if [ -n "$missing" ]; then echo "The PostgreSQL build needs libraries this image does not have:"; echo "$missing"; exit 1; fi

# /data/coyote is the node's data folder: Linux's per-user default
# ($XDG_DATA_HOME/coyote), so `docker exec <c> coyote status` and every
# other command find the node without --data-dir.
#
# COYOTE_DASHBOARD_LISTEN (D68): the setup page and the control panel
# listen on the container's 0.0.0.0:7480 so the host can reach them through
# -p 127.0.0.1:7480:7480 (never publish it on 0.0.0.0). A one-time sign-in
# link is still needed (docker logs, or `docker exec <c> coyote dashboard`).
# coyote ignores it outside a container and with --network host. Turn it
# off with -e COYOTE_DASHBOARD_LISTEN= .
ENV XDG_DATA_HOME=/data \
    HOME=/data \
    COYOTE_PG_CACHE=/opt/coyote/pg \
    COYOTE_DASHBOARD_LISTEN=0.0.0.0:7480 \
    PATH=/usr/local/bin:/opt/coyote/pg/current/bin:/usr/sbin:/usr/bin:/sbin:/bin

LABEL org.opencontainers.image.title="CoyoteDB" \
      org.opencontainers.image.description="PostgreSQL 18 on one or more machines, with automatic failover" \
      org.opencontainers.image.version="${COYOTE_VERSION}" \
      org.opencontainers.image.licenses="Apache-2.0"

VOLUME ["/data"]
# 7481: cluster port (node to node, mutual TLS). 5432: client port (TLS).
# 7480: setup page and control panel (plain HTTP, sign-in link required):
# publish it on the host's loopback only, -p 127.0.0.1:7480:7480.
EXPOSE 7481 5432 7480
# coyote stops Postgres cleanly on SIGTERM (fast shutdown, up to 30 s, then
# immediate). Give it time: `docker run --stop-timeout 120`, compose
# `stop_grace_period: 2m`. Docker's default of 10 s is too short.
STOPSIGNAL SIGTERM
USER coyote
WORKDIR /data
HEALTHCHECK --interval=30s --timeout=20s --start-period=5m --retries=3 \
  CMD ["/usr/local/bin/coyote", "status", "--json"]
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/coyote"]
# `setup` (D68): on an empty volume it serves the setup page and waits; on
# a volume that is already in a cluster it just starts the node, so the
# same command survives every restart. `up` / `join` / `witness` still work.
CMD ["setup"]

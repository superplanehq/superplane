ARG UBUNTU_VERSION=22.04
ARG GO_VERSION=1.27.4
ARG PLAYWRIGHT_GO_VERSION=v0.6201.1
ARG RUNNER_IMAGE="ubuntu:${UBUNTU_VERSION}"
ARG APPLICATION_IMAGE="alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf"
# Alpine replaces old package revisions. Keep a minimum version.
ARG ALPINE_NODEJS_MIN_VERSION=24.22.3-r0
ARG ARTIFACTS_STAGE=builder

# Optional CI module caches. `make image.build` replaces these with
# --build-context when tmp/go and tmp/go-build exist. Release builds keep
# the empty stages and download modules as before.
FROM scratch AS ci-go-mod
FROM scratch AS ci-go-build
FROM ghcr.io/securego/gosec@sha256:7bcf1edbab3e80d8006a28d53e7031a9c9775be8eec30679e4adc1f51d272121 AS gosec

# Login uses no native execution helpers. Keep its dependency resolution locked
# and independent of the compiled-artifacts path used by CI.
FROM ${APPLICATION_IMAGE} AS cursor-sdk
ARG ALPINE_NODEJS_MIN_VERSION
RUN apk add --no-cache "nodejs>=${ALPINE_NODEJS_MIN_VERSION}" npm
WORKDIR /opt/cursor-sdk
COPY release/cursor-login/package.json release/cursor-login/package-lock.json ./
RUN npm ci --omit=dev --omit=optional --ignore-scripts && npm cache clean --force && \
  node -e 'if (typeof require("@cursor/sdk").Cursor.auth.login !== "function") process.exit(1)'

# ----------------------------------------------------------------------------------------------------------------------
# Development stage with tools installed.
# Used for local development and testing.
# ----------------------------------------------------------------------------------------------------------------------

FROM ubuntu:${UBUNTU_VERSION} AS dev-base

ARG GO_VERSION
ARG PLAYWRIGHT_GO_VERSION

WORKDIR /opt/install
COPY scripts/docker /opt/install-scripts

ENV GO_VERSION=${GO_VERSION}
ENV PATH="/usr/local/go/bin:${PATH}"
ENV GOPATH="/go"
ENV GOBIN="/go/bin"
ENV PATH="${GOBIN}:${PATH}"
ENV GOPROXY="https://proxy.golang.org|direct"
ENV PLAYWRIGHT_BROWSERS_PATH="/ms-playwright"

RUN sed -i -e 's|http://archive.ubuntu.com/ubuntu|http://azure.archive.ubuntu.com/ubuntu|g' \
  -e 's|http://security.ubuntu.com/ubuntu|http://azure.archive.ubuntu.com/ubuntu|g' /etc/apt/sources.list && \
  apt-get update && \
  apt-get install -y --no-install-recommends bash ca-certificates git make unzip && \
  apt-get clean && \
  rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*

RUN bash /opt/install-scripts/install-go.sh "${GO_VERSION}"
RUN bash /opt/install-scripts/install-nodejs.sh
RUN bash /opt/install-scripts/install-postgresql-client.sh
RUN bash /opt/install-scripts/install-gomigrate.sh
RUN bash /opt/install-scripts/install-protoc.sh

RUN export GOMODCACHE=/tmp/go-mod GOCACHE=/tmp/go-build && \
  go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6 && \
  go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.0 && \
  go install github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-grpc-gateway@v2.26.3 && \
  go install github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv2@v2.26.3 && \
  go install github.com/air-verse/air@latest && \
  go install github.com/mgechev/revive@v1.8.0 && \
  GOBIN=/usr/local/bin go install github.com/google/osv-scanner/v2/cmd/osv-scanner@v2.7.0 && \
  go install gotest.tools/gotestsum@v1.12.3 && \
  go install github.com/mxschmitt/playwright-go/cmd/playwright@"${PLAYWRIGHT_GO_VERSION}" && \
  rm -rf /tmp/go-mod /tmp/go-build /go/pkg/* /root/.cache/* /root/.config/go/telemetry

WORKDIR /app

RUN mkdir -p "${PLAYWRIGHT_BROWSERS_PATH}"
RUN playwright install chromium-headless-shell --with-deps
RUN rm -rf /opt/install /opt/install-scripts /tmp/*

COPY scripts/docker/install-bun.sh /tmp/install-bun.sh
RUN bash /tmp/install-bun.sh && rm /tmp/install-bun.sh

COPY --from=gosec /bin/gosec /usr/local/bin/gosec

CMD [ "/bin/bash",  "-c", "sleep infinity" ]

# ----------------------------------------------------------------------------------------------------------------------
# Builder stage to create production artifacts.
# Used to build the final runner image.
# ----------------------------------------------------------------------------------------------------------------------

FROM dev-base AS dev
COPY --from=cursor-sdk /opt/cursor-sdk /opt/cursor-sdk

FROM dev AS builder

ARG BASE_URL=https://app.superplane.com
ARG VITE_ASSET_BASE_URL=
ARG FRONTEND_PREBUILT=0
ARG GO_BUILD_TAGS=

WORKDIR /app
COPY pkg /app/pkg
COPY ee /app/ee
COPY LICENSE NOTICE /app/
COPY cmd /app/cmd
COPY go.mod /app/go.mod
COPY go.sum /app/go.sum
COPY db/migrations /app/db/migrations
COPY db/data_migrations /app/db/data_migrations
COPY docker-entrypoint.sh /app/docker-entrypoint.sh
COPY web_src /app/web_src
COPY protos /app/protos
COPY api/swagger /app/api/swagger
COPY rbac /app/rbac
COPY templates /app/templates
ENV GOMODCACHE=/go/pkg/mod
ENV GOCACHE=/go/go-build-cache
RUN --mount=from=ci-go-mod,target=/mnt/ci-go-mod \
    --mount=from=ci-go-build,target=/mnt/ci-go-build \
    mkdir -p "${GOMODCACHE}" "${GOCACHE}" && \
    if [ -n "$(ls -A /mnt/ci-go-mod 2>/dev/null)" ]; then \
      cp -a /mnt/ci-go-mod/. "${GOMODCACHE}/"; \
    fi && \
    if [ -n "$(ls -A /mnt/ci-go-build 2>/dev/null)" ]; then \
      cp -a /mnt/ci-go-build/. "${GOCACHE}/"; \
    fi && \
    go run ./cmd/runner-integrations && \
    rm -rf build && CGO_ENABLED=0 go build -tags "${GO_BUILD_TAGS}" -o build/superplane cmd/server/main.go

WORKDIR /app/web_src
RUN if [ "$FRONTEND_PREBUILT" = "1" ]; then \
      echo "Using prebuilt frontend assets from build context"; \
    else \
      npm install && \
      if [ -n "$VITE_ASSET_BASE_URL" ]; then \
        NODE_OPTIONS=--max-old-space-size=4096 VITE_BASE_URL=$BASE_URL VITE_ASSET_BASE_URL=$VITE_ASSET_BASE_URL npm run build; \
      else \
        NODE_OPTIONS=--max-old-space-size=4096 VITE_BASE_URL=$BASE_URL npm run build; \
      fi; \
    fi

# ----------------------------------------------------------------------------------------------------------------------
# Demo runner: single-container image with embedded Postgres and RabbitMQ.
# Used to build the demo image.
# ----------------------------------------------------------------------------------------------------------------------

FROM ${RUNNER_IMAGE} AS demo

ENV DEBIAN_FRONTEND=noninteractive

LABEL org.opencontainers.image.title="superplane-demo" \
  org.opencontainers.image.description="SuperPlane demo image with embedded PostgreSQL and RabbitMQ for local trials." \
  org.opencontainers.image.vendor="SuperPlane" \
  org.opencontainers.image.source="https://github.com/superplanehq/superplane" \
  org.opencontainers.image.url="https://superplane.com" \
  org.opencontainers.image.documentation="https://docs.superplane.com"

RUN apt-get update && \
  apt-get install -y --no-install-recommends \
  postgresql \
  postgresql-contrib \
  rabbitmq-server \
  ca-certificates \
  curl \
  git && \
  ln -s /usr/lib/postgresql/*/bin/* /usr/local/bin/ && \
  rm -rf /var/lib/apt/lists/*

# Install Node.js for localtunnel.
COPY scripts/docker/install-nodejs.sh /tmp/install-nodejs.sh
RUN bash /tmp/install-nodejs.sh && rm /tmp/install-nodejs.sh
COPY --from=cursor-sdk /opt/cursor-sdk /opt/cursor-sdk

# We still need the PostgreSQL client tools (createdb/migrate) as in the main runner.
COPY scripts/docker/install-postgresql-client.sh /tmp/install-postgresql-client.sh
RUN bash /tmp/install-postgresql-client.sh && rm /tmp/install-postgresql-client.sh

WORKDIR /app

COPY --from=builder /usr/bin/createdb /usr/bin/createdb
COPY --from=builder /usr/bin/migrate /usr/bin/migrate
COPY --from=builder /app/build/superplane /app/build/superplane
COPY --from=builder /app/docker-entrypoint.sh /app/docker-entrypoint.sh
COPY --from=builder /app/db/migrations /app/db/migrations
COPY --from=builder /app/db/data_migrations /app/db/data_migrations
COPY --from=builder /app/pkg/web/assets/dist /app/pkg/web/assets/dist
COPY --from=builder /app/api/swagger /app/api/swagger
COPY --from=builder /app/rbac /app/rbac
COPY --from=builder /app/templates /app/templates
COPY --from=builder /app/LICENSE /app/NOTICE /app/
COPY --from=builder /app/ee/LICENSE /app/ee/LICENSE

# Trial entrypoint that runs embedded Postgres and RabbitMQ and then SuperPlane.
COPY release/superplane-demo-image/entrypoint.sh /app/entrypoint.sh
COPY release/superplane-demo-image/gen-superplane-env.sh /app/gen-superplane-env.sh
COPY release/superplane-demo-image/spinner.sh /app/spinner.sh
RUN chmod +x /app/entrypoint.sh /app/docker-entrypoint.sh /app/gen-superplane-env.sh /app/spinner.sh

EXPOSE 8000

ENTRYPOINT ["/app/entrypoint.sh"]

# ----------------------------------------------------------------------------------------------------------------------
# Runner stage to run the application.
# Used as the final image.
# ----------------------------------------------------------------------------------------------------------------------

# CI supplies a small context with compiled artifacts. Release builds use
# the builder stage above. Both paths use the same runtime image definition.
FROM scratch AS prebuilt
COPY app /app
COPY usr /usr

FROM ${ARTIFACTS_STAGE} AS artifacts

FROM ${APPLICATION_IMAGE} AS runner

ARG ALPINE_NODEJS_MIN_VERSION
ARG SUPERPLANE_VERSION=dev
ARG SOURCE_REVISION=unknown
ENV SUPERPLANE_VERSION=${SUPERPLANE_VERSION}

LABEL org.opencontainers.image.title="superplane" \
  org.opencontainers.image.description="SuperPlane" \
  org.opencontainers.image.vendor="SuperPlane" \
  org.opencontainers.image.source="https://github.com/superplanehq/superplane" \
  org.opencontainers.image.url="https://superplane.com" \
  org.opencontainers.image.documentation="https://docs.superplane.com" \
  org.opencontainers.image.version="${SUPERPLANE_VERSION}" \
  org.opencontainers.image.revision="${SOURCE_REVISION}"

# Use native client tools; Ubuntu executables depend on glibc.
RUN apk add --no-cache bash ca-certificates curl "nodejs>=${ALPINE_NODEJS_MIN_VERSION}" postgresql17-client=17.12-r0 \
  'busybox>=1.37.0-r32' 'libcrypto3>=3.5.9-r1' 'libssl3>=3.5.9-r1' 'zlib>=1.4-r0'

# We don't need Docker health checks, since these containers
# are intended to run in Kubernetes pods, which have probes.
HEALTHCHECK NONE

WORKDIR /app
RUN chown nobody /app
COPY --from=cursor-sdk /opt/cursor-sdk /opt/cursor-sdk

# Copy every artifact needed to run the application from previous stages
COPY --from=artifacts --chown=nobody:root /usr/bin/migrate /usr/bin/migrate
COPY --from=artifacts --chown=nobody:root /app/build/superplane /app/build/superplane
COPY --from=artifacts --chown=nobody:root /app/docker-entrypoint.sh /app/docker-entrypoint.sh
COPY --from=artifacts --chown=nobody:root /app/db/migrations /app/db/migrations
COPY --from=artifacts --chown=nobody:root /app/db/data_migrations /app/db/data_migrations
COPY --from=artifacts --chown=nobody:root /app/pkg/web/assets/dist /app/pkg/web/assets/dist
COPY --from=artifacts --chown=nobody:root /app/api/swagger /app/api/swagger
COPY --from=artifacts --chown=nobody:root /app/rbac /app/rbac
COPY --from=artifacts --chown=nobody:root /app/templates /app/templates
COPY --from=artifacts --chown=nobody:root /app/LICENSE /app/NOTICE /app/
COPY --from=artifacts --chown=nobody:root /app/ee/LICENSE /app/ee/LICENSE

USER nobody

CMD ["bash", "/app/docker-entrypoint.sh"]

# syntax=docker/dockerfile:1

# --- Étape 1 : build du front SvelteKit (site statique prérendu) ---------------
# node:22-alpine épinglé par digest — même digest qu'academie (Dockerfile.app).
FROM node:22-alpine@sha256:16e22a550f3863206a3f701448c45f7912c6896a62de43add43bb9c86130c3e2 AS web-build
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN --mount=type=cache,target=/root/.npm npm ci --prefer-offline --no-audit --fund=false
COPY web/ ./
RUN npm run build

# --- Étape 2 : build du serveur Go --------------------------------------------
# golang:1.25-alpine épinglé par digest — même digest qu'academie (Dockerfile.app).
# 2026-10-26 (VOC) : Go 1.26.10 (stdlib 1.25.x non corrigée amont) ; go.mod reste en 1.25.0.
FROM golang:1.26-alpine@sha256:27f2d3b83cfc5803c8078f8e730af0f7c431bf067afaec8f60a36fb763187cba AS go-build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY apperror/ ./apperror/
# Répertoire de sauvegardes vide, dont l'ownership (65532) sera hérité par le
# volume nommé fire_backups à sa première création (pattern social-publisher).
RUN mkdir -p /emptybackups
ARG VERSION=dev
ARG GIT_SHA=unknown
ARG BUILD_DATE=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.gitSHA=${GIT_SHA} -X main.buildDate=${BUILD_DATE}" \
    -o /out/server ./cmd/server

# --- Étape 3 : image d'exécution minimale (distroless, non-root) ---------------
# gcr.io/distroless/static-debian12:nonroot épinglé par digest — même digest qu'academie.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:d093aa3e30dbadd3efe1310db061a14da60299baff8450a17fe0ccc514a16639
LABEL org.opencontainers.image.title="FireBudget"
WORKDIR /app
COPY --from=go-build /out/server /app/server
COPY --from=web-build /src/web/build /app/static
COPY --from=go-build --chown=65532:65532 /emptybackups /backups

ENV FIRE_HTTP_ADDR=":8080" \
    FIRE_STATIC_DIR="/app/static" \
    FIRE_METRICS_ADDR=":9091"

# 8080 = surface publique (Traefik, routage par file-provider). 9091 = /metrics
# Prometheus, réseau Docker interne UNIQUEMENT (aucune règle Traefik ne le référence).
EXPOSE 8080 9091
USER nonroot:nonroot

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/app/server", "-healthcheck"]

ENTRYPOINT ["/app/server"]

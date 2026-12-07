# syntax=docker/dockerfile:1
# The whole application in one statically linked Go binary (standard library
# only, tzdata embedded): multi-stage build, minimal runtime image, non-root
# uid 1000 with the host's `temper` group (GID from TEMPER_GID).
#
# Build stage: golang + cache mounts (repeat builds stay fast).
########## stage 1: build ##########
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
# stdlib only — nothing to download; the cache mounts keep repeat builds fast
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/monitor .

########## stage 2: runtime ##########
FROM alpine:3.25
ARG TEMPER_GID=3000
# ca-certificates: HTTPS to api.pushover.net. Time zones are embedded in the
# binary (time/tzdata), so no tzdata package is needed.
RUN apk add --no-cache ca-certificates \
 && addgroup -g "${TEMPER_GID}" temper \
 && adduser -D -u 1000 monitor \
 && addgroup monitor temper \
 && mkdir -p /data \
 && chown monitor:monitor /data
COPY --from=build /out/monitor /app/monitor
USER monitor
WORKDIR /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
# plain CMD (no ENTRYPOINT), so one-offs are easy:
#   docker compose exec monitor /app/monitor read --verbose
CMD ["/app/monitor", "serve"]

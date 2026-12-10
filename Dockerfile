# syntax=docker/dockerfile:1.7

# -----------------------------------------------------------------------------
# Builder
# -----------------------------------------------------------------------------
FROM golang:1.27-alpine AS builder

RUN apk add --no-cache ca-certificates git build-base

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown

ENV CGO_ENABLED=0
ENV GOOS=linux

RUN go build -trimpath -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildTime=${BUILD_TIME}" \
    -o /out/wmp-api ./cmd/api
RUN go build -trimpath -ldflags="-s -w" -o /out/wmp-worker ./cmd/worker

# golang-migrate CLI for pre-deploy / one-off migrations on Render and similar hosts
RUN go install -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@v4.18.2 \
    && cp "$(go env GOPATH)/bin/migrate" /out/migrate

# -----------------------------------------------------------------------------
# Runtime (non-root, minimal)
# -----------------------------------------------------------------------------
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata curl \
    && addgroup -S wmp && adduser -S -G wmp -u 10001 wmp

WORKDIR /app

COPY --from=builder /out/wmp-api /app/wmp-api
COPY --from=builder /out/wmp-worker /app/wmp-worker
COPY --from=builder /out/migrate /app/migrate
COPY migrations /app/migrations

USER wmp:wmp

EXPOSE 8080

ENV HTTP_ADDR=:8080 \
    APP_ENV=production \
    WORKER_MODE=external \
    SWAGGER_ENABLED=false \
    LOG_LEVEL=info

HEALTHCHECK --interval=15s --timeout=3s --start-period=20s --retries=3 \
    CMD curl -fsS http://127.0.0.1:${PORT:-8080}/health || exit 1

# Default command is the API. Override with /app/wmp-worker for the worker service.
ENTRYPOINT ["/app/wmp-api"]

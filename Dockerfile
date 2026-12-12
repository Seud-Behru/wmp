# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder

WORKDIR /src

# Download dependencies cleanly first to maximize layer cache reuse.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/wmp-api ./cmd/api \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/wmp-worker ./cmd/worker

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S -g 10001 wmp \
    && adduser -S -u 10001 -G wmp wmp

WORKDIR /app

COPY --from=builder /out/wmp-api /usr/local/bin/wmp-api
COPY --from=builder /out/wmp-worker /usr/local/bin/wmp-worker
COPY --chown=wmp:wmp migrations /app/migrations

USER wmp:wmp

EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://127.0.0.1:8080/health || exit 1

ENTRYPOINT ["/usr/local/bin/wmp-api"]

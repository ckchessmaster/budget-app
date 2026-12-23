FROM golang:1.27-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG APP_VERSION=dev

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X github.com/ckchessmaster/budget-app/backend/internal/server.BuildVersion=${APP_VERSION}" -o /out/api ./cmd/api \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker

FROM alpine:3.20

# Tesseract/Leptonica default to one OpenMP thread per host core. Inside a
# cgroup-limited pod (500m API, 1000m sync-worker) that oversubscribes the CPU
# quota and gets the whole pod CFS-throttled during OCR. Cap it at 1 thread.
ENV OMP_THREAD_LIMIT=1

RUN apk add --no-cache ca-certificates tesseract-ocr tesseract-ocr-data-eng poppler-utils \
 && addgroup -g 10001 -S app \
 && adduser -u 10001 -S -G app app

COPY --from=builder /out/api /usr/local/bin/api
COPY --from=builder /out/migrate /usr/local/bin/migrate
# The Temporal sync worker shares this image. Bank sync never runs unless something
# polls the task queue, and shipping the binary without deploying a container for it
# is how sync came to be silently dead in production.
COPY --from=builder /out/worker /usr/local/bin/worker

USER 10001:10001
EXPOSE 8080

# Docker/Compose-only healthcheck (Kubernetes ignores this and uses its own
# probes). /livez checks process liveness without depending on Postgres or
# Temporal, so a transient dependency restart does not mark the container
# unhealthy. Containers running /usr/local/bin/worker or /usr/local/bin/migrate
# from this image do not listen on :8080 and must set healthcheck: disabled.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/livez || exit 1

ENTRYPOINT ["/usr/local/bin/api"]

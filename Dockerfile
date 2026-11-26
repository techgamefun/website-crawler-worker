FROM golang:1.24.4-bookworm AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/website-crawler-worker ./cmd/worker

FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system worker \
    && useradd --system --create-home --gid worker --home-dir /home/worker --shell /usr/sbin/nologin worker

COPY --from=build /out/website-crawler-worker /usr/local/bin/website-crawler-worker
USER worker:worker
ENTRYPOINT ["/usr/local/bin/website-crawler-worker"]

FROM golang:1.25.0-bookworm AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/website-crawler-worker ./cmd/worker
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/website-crawler-service ./cmd/server

FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        ca-certificates \
        chromium \
        chromium-sandbox \
        fonts-liberation \
        fonts-noto-color-emoji \
        fonts-noto-core \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system worker \
    && useradd --system --create-home --gid worker --home-dir /home/worker --shell /usr/sbin/nologin worker

COPY --from=build /out/website-crawler-worker /usr/local/bin/website-crawler-worker
COPY --from=build /out/website-crawler-service /usr/local/bin/website-crawler-service
ENV CHROME_EXECUTABLE_PATH=/usr/bin/chromium
ENV HOME=/home/worker \
    XDG_CONFIG_HOME=/home/worker/.config \
    XDG_CACHE_HOME=/home/worker/.cache \
    GOMAXPROCS=2 \
    GOMEMLIMIT=512MiB
EXPOSE 8001
USER worker:worker
CMD ["/usr/local/bin/website-crawler-worker"]

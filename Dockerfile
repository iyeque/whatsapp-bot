# Dockerfile for the Maximus (whatsmeow) bot — runs on Enzonic panel / any VPS.
#
# Build:  docker build -t maximus-bot .
# Run:    docker run --env-file .env -v /data:/data maximus-bot
#
# Notes:
# - Go 1.25 (matches go.mod). modernc.org/sqlite is pure Go (no cgo), but the
#   audio path may shell out to ffmpeg for conversion, so install it.
# - Persist the WhatsApp session + SQLite under /data (mounted volume) so the
#   account/login survives restarts.
# - The bot must stay running (it holds the WhatsApp WebSocket); run in foreground.

FROM golang:1.25-bookworm AS build
WORKDIR /src
# Cache deps
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/maximus-bot .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates ffmpeg tzdata \
    && rm -rf /var/lib/apt/lists/*
# Non-root
RUN useradd -r -u 10001 -m -d /data bot
WORKDIR /app
COPY --from=build /out/maximus-bot /app/maximus-bot
RUN mkdir -p /data && chown -R bot:bot /data /app
USER bot
# Config/db/volume location. Point DB_PATH and session store under /data.
ENV DB_PATH=/data/whatsapp.db
ENV HOME=/data
VOLUME ["/data"]
ENTRYPOINT ["/app/maximus-bot"]
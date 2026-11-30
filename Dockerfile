# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS builder
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=0.0.0-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X github.com/divmora/show-and-tell-inbox/internal/version.Version=${VERSION}" \
    -o /out/show-and-tell-inbox ./cmd/inbox

FROM debian:bookworm-slim
ARG VERSION=0.0.0-dev
LABEL org.opencontainers.image.title="show-and-tell-inbox" \
      org.opencontainers.image.description="ShowAndTell Inbox: self-hosted backend that receives, stores and replays ShowAndTell SDK recordings" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://github.com/divmora/show-and-tell-inbox" \
      org.opencontainers.image.licenses="Elastic-2.0" \
      org.opencontainers.image.vendor="DIVMORA Technologies"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --home /home/app --create-home app \
    && mkdir -p /data && chown app /data
COPY --from=builder /out/show-and-tell-inbox /usr/local/bin/show-and-tell-inbox
USER 10001
WORKDIR /home/app
ENV INBOX_DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s CMD ["/usr/local/bin/show-and-tell-inbox", "version"]
ENTRYPOINT ["/usr/local/bin/show-and-tell-inbox"]
CMD ["serve"]

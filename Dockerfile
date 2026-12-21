# Multi-stage static cross-build for MiMate (read-only rootfs, non-root UID 10001)
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

WORKDIR /src
RUN apk add --no-cache ca-certificates tzdata

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=v0.8.0
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags="-s -w -X main.Version=${VERSION}" \
    -o /out/mimate ./cmd/mimate

FROM scratch

LABEL org.opencontainers.image.title="MiMate" \
      org.opencontainers.image.description="Clean-room, read-only-by-default, sleep-safe self-hosted data logger for Xiaomi EVs" \
      org.opencontainers.image.source="https://github.com/MakeDieOrz/mimate" \
      org.opencontainers.image.licenses="MIT"

COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=builder /out/mimate /mimate

USER 10001:10001
EXPOSE 4000

ENTRYPOINT ["/mimate"]
CMD ["serve"]

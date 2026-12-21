# Multi-stage static build for MiMate (read-only rootfs, non-root UID 10001)
FROM golang:1.26-alpine AS builder

WORKDIR /src
RUN apk add --no-cache ca-certificates tzdata

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
ARG VERSION=v0.1.0-dev
RUN CGO_ENABLED=0 go build \
    -trimpath \
    -ldflags="-s -w -X main.Version=${VERSION}" \
    -o /out/mimate ./cmd/mimate

FROM scratch

COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=builder /out/mimate /mimate

USER 10001:10001
EXPOSE 4000

ENTRYPOINT ["/mimate"]
CMD ["serve"]

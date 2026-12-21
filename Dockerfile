# syntax=docker/dockerfile:1

ARG GO_VERSION=1.27
FROM golang:${GO_VERSION}-alpine AS builder
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/chaguzi ./cmd/chaguzi && \
    mkdir -p /out/local_media

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=builder /out/chaguzi /app/chaguzi
COPY --from=builder --chown=65532:65532 /out/local_media /app/local_media
ENV PORT=8080 \
    LOCAL_STORAGE_DIR=/app/local_media
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 CMD ["/app/chaguzi", "-healthcheck"]
ENTRYPOINT ["/app/chaguzi"]

# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/chaguzi ./cmd/chaguzi

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/chaguzi /chaguzi
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/chaguzi"]

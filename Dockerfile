# syntax=docker/dockerfile:1

FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod ./
COPY src ./src
COPY tests ./tests
COPY data ./data

# Verify full unit, edge-case, and invariant suite inside deterministic Linux build environment
RUN CGO_ENABLED=0 go test -v ./tests/...

# Build static zero-dependency binary
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/bondengine ./src/cmd/bondengine

FROM alpine:3.21

WORKDIR /app
COPY --from=builder /out/bondengine /app/bondengine
COPY --from=builder /app/data/sample_portfolio.json /app/data/sample_portfolio.json

ENTRYPOINT ["/app/bondengine"]
CMD ["-input", "/app/data/sample_portfolio.json"]

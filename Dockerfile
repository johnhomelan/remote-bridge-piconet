# --- Stage 1: Build the Go binary ---
FROM golang:1.22-alpine AS builder

# Install build dependencies
RUN apk add --no-cache git build-base

WORKDIR /app

# Copy dependency files and pre-download
COPY go.mod ./
RUN go mod download

# Copy application source code
COPY . .

# Run unit tests to ensure stability
RUN go test -v ./...

# Build statically linked binary
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o remote-bridge-piconet main.go

# --- Stage 2: Final minimal runtime image ---
FROM alpine:latest

# Install standard CA certificates (for secure TCP bridges)
RUN apk add --no-cache ca-certificates tzdata

# Create directory structure
RUN mkdir -p /etc/remote-bridge-piconet

# Copy compiled binary from builder
COPY --from=builder /app/remote-bridge-piconet /usr/bin/remote-bridge-piconet

# Copy default config file
COPY --from=builder /app/bridge.cfg /etc/remote-bridge-piconet/bridge.cfg

# This bridge is client-only: it dials out to a Remote Bridge server, so no port is exposed.

# Set entrypoint
ENTRYPOINT ["/usr/bin/remote-bridge-piconet", "-config", "/etc/remote-bridge-piconet/bridge.cfg"]

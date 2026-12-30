# Build stage: pinned to the runner's native platform (--platform=$BUILDPLATFORM)
# so the Go compiler never runs under emulation; TARGETOS/TARGETARCH select
# the target platform for each image in a multi-arch build.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

ARG TARGETOS
ARG TARGETARCH
# Injected by CI (see .github/workflows/docker.yml). The Docker build context
# excludes .git (.dockerignore), so untagged builds construct
# v0.0.0-YYYYMMDD[-<short-sha>] from the build date and optional REVISION arg.
ARG VERSION=dev
ARG REVISION=

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./

# Download dependencies
RUN go mod download

# Copy source code
COPY . .

# Build the binary. Untagged builds (VERSION=dev) get v0.0.0-YYYYMMDD[-<short-sha>].
RUN if [ "$VERSION" = "dev" ]; then \
      SHORT_SHA="$(printf '%.7s' "$REVISION")"; \
      if [ -n "$SHORT_SHA" ]; then VERSION="v0.0.0-$(date -u +%Y%m%d)-${SHORT_SHA}"; \
      else VERSION="v0.0.0-$(date -u +%Y%m%d)"; fi; \
    fi && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -ldflags="-s -w -X github.com/twooding/anthesis/internal/version.Version=${VERSION}" -trimpath -o anthesis ./cmd/anthesis

# Runtime stage
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

# Install ca-certificates for HTTPS requests if needed
RUN apk --no-cache add ca-certificates

WORKDIR /app

# Create .ssh directory for potential SSH keys if needed
RUN mkdir -p /root/.ssh && chmod 700 /root/.ssh

# Copy the binary from builder stage
COPY --from=builder /app/anthesis ./

# Expose the web port; bind all container interfaces so host port forwarding works
ENV ANTHESIS_WEB_HOST=0.0.0.0
EXPOSE 8080

# Run the web interface
CMD ["./anthesis", "web"]
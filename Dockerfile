# Build stage: pinned to the runner's native platform (--platform=$BUILDPLATFORM)
# so the Go compiler never runs under emulation; TARGETOS/TARGETARCH select
# the target platform for each image in a multi-arch build.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder

ARG TARGETOS
ARG TARGETARCH
# Injected by CI from the git tag (see .github/workflows/docker.yml); "dev" for local builds.
ARG VERSION=dev

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./

# Download dependencies
RUN go mod download

# Copy source code
COPY . .

# Build the binary.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -ldflags="-s -w -X github.com/twooding/anthesis/internal/version.Version=${VERSION}" -trimpath -o anthesis ./cmd/anthesis

# Runtime stage
FROM alpine:latest

# Install ca-certificates for HTTPS requests if needed
RUN apk --no-cache add ca-certificates

WORKDIR /app

# Create .ssh directory for potential SSH keys if needed
RUN mkdir -p /root/.ssh && chmod 700 /root/.ssh

# Copy the binary from builder stage
COPY --from=builder /app/anthesis ./

# Expose the web port
EXPOSE 8080

# Run the web interface
CMD ["./anthesis", "web"]
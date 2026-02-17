# Build stage
FROM golang:1.24-alpine AS builder

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./

# Download dependencies
RUN go mod download

# Copy source code
COPY . .

# Build the binary
RUN go build -ldflags="-s -w" -trimpath -o anthesis cmd/anthesis/main.go

# Runtime stage
FROM alpine:latest

# Install ca-certificates for HTTPS requests if needed
RUN apk --no-cache add ca-certificates

WORKDIR /root/

# Create .ssh directory for potential SSH keys if needed
RUN mkdir -p /root/.ssh && chmod 700 /root/.ssh

# Copy the binary from builder stage
COPY --from=builder /app/anthesis .

# Expose the web port
EXPOSE 8080

# Run the web interface
CMD ["./anthesis", "web"]
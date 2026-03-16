# Build stage
FROM golang:1.26-alpine AS builder

# Install build dependencies
RUN apk add --no-cache git gcc musl-dev sqlite-dev

WORKDIR /build

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the binary
RUN CGO_ENABLED=1 GOOS=linux go build -a -installsuffix cgo \
    -ldflags="-s -w" \
    -o php-etymon ./cmd/php-etymon

# Runtime stage
FROM alpine:latest

# Install runtime dependencies
RUN apk add --no-cache ca-certificates sqlite-libs

WORKDIR /app

# Copy binary from builder
COPY --from=builder /build/php-etymon /app/php-etymon

# Create non-root user
RUN addgroup -g 1000 phplsp && \
    adduser -D -u 1000 -G phplsp phplsp && \
    chown -R phplsp:phplsp /app

USER phplsp

# Set environment variables
ENV PHP_LSP_LOG_LEVEL=info
ENV PHP_LSP_LOG_FORMAT=json

ENTRYPOINT ["/app/php-etymon"]

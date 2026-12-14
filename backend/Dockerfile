# syntax=docker/dockerfile:1.7

# ---- Builder Stage ----
FROM --platform=$BUILDPLATFORM golang:1.26.0-bookworm AS builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /app
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
	--mount=type=cache,target=/root/.cache/go-build \
	CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o main ./cmd/server/main.go

# ---- Final Stage ----
# Use nonroot variant for security (runs as UID 65532)
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=builder /app/main .
EXPOSE 8080

# Healthcheck endpoint (requires adding -healthcheck flag to main.go)
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD ["/app/main", "-healthcheck"]

ENTRYPOINT ["/app/main"]
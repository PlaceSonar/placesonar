# =============================================================================
# PlaceSonar — Go suggestion service (multi-stage, static binary)
# =============================================================================

# --- Build stage -------------------------------------------------------------
FROM golang:1.27-alpine AS build
WORKDIR /src

# Cache module downloads in their own layer.
COPY go.mod go.sum ./
RUN go mod download

# Build a fully static, stripped binary (no CGO -> runs on distroless/static).
COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /placesonar ./cmd/placesonar

# --- Runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12
COPY --from=build /placesonar /placesonar
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/placesonar"]

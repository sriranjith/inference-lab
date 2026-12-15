# Platform API image: HTTP API, gateway and the web UI.
FROM --platform=$BUILDPLATFORM golang:1.27 AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY api ./api
COPY cmd/platform-api ./cmd/platform-api
COPY internal ./internal
ARG TARGETOS TARGETARCH VERSION=dev COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X inference.local/lab/internal/version.Version=${VERSION} -X inference.local/lab/internal/version.Commit=${COMMIT}" \
    -o /platform-api ./cmd/platform-api

FROM --platform=$BUILDPLATFORM node:24 AS frontend
WORKDIR /src
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=backend /platform-api /platform-api
COPY --from=frontend /src/dist /app/ui/
USER 65532:65532
ENTRYPOINT ["/platform-api"]

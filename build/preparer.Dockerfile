# Artifact preparer image, run by ModelArtifact Jobs.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY api ./api
COPY cmd/preparer ./cmd/preparer
COPY internal ./internal
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /preparer ./cmd/preparer

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /preparer /preparer
USER 65532:65532
ENTRYPOINT ["/preparer"]

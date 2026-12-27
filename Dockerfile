# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY api api
COPY cmd cmd
COPY internal internal

ARG TARGETOS TARGETARCH VERSION=dev
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -o /out/ \
      -ldflags "-s -w -X github.com/areebahmeddd/superbox/internal/version.release=$VERSION" \
      ./cmd/superboxd ./cmd/superbox-probe

FROM gcr.io/distroless/static-debian13:nonroot AS probe
COPY --from=build /out/superbox-probe /superbox-probe
ENTRYPOINT ["/superbox-probe"]

FROM gcr.io/distroless/static-debian13:nonroot AS superboxd
COPY --from=build /out/superboxd /superboxd
ENTRYPOINT ["/superboxd"]

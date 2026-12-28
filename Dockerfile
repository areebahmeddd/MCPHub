# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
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

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS base

FROM base AS probe
COPY --from=build /out/superbox-probe /superbox-probe
ENTRYPOINT ["/superbox-probe"]

FROM base AS superboxd
COPY --from=build /out/superboxd /superboxd
ENTRYPOINT ["/superboxd"]

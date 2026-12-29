# syntax=docker/dockerfile:1
# Production image: static binaries (server + goisan) on distroless, non-root.
# templ output (*_templ.go) is committed, so the build needs no templ step.
FROM golang:1.26-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags "-s -w -X main.version=${VERSION}" -o /out/server ./cmd/server \
 && go build -ldflags "-s -w -X main.version=${VERSION}" -o /out/goisan ./cmd/goisan

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /usr/local/bin/server
COPY --from=build /out/goisan /usr/local/bin/goisan
ENV APP_ENV=production APP_PORT=8080
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/server"]

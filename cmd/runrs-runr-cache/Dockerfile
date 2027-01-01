FROM --platform=$BUILDPLATFORM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/runrs-runr-cache ./cmd/runrs-runr-cache
COPY internal/cache ./internal/cache
COPY internal/cacheapi ./internal/cacheapi
COPY internal/buildinfo ./internal/buildinfo
ARG TARGETARCH
ARG RUNRS_RUNR_VERSION=devel
ARG RUNRS_RUNR_REVISION
RUN pkg=github.com/derDeno/runrs-runr/internal/buildinfo && CGO_ENABLED=0 GOARCH=$TARGETARCH go build -trimpath -ldflags "-X $pkg.Version=$RUNRS_RUNR_VERSION -X $pkg.Revision=$RUNRS_RUNR_REVISION" -o /cache ./cmd/runrs-runr-cache

FROM ubuntu:24.04 AS keys
FROM alpine:3.23
COPY --from=keys /usr/share/keyrings/ubuntu-archive-keyring.gpg /usr/share/keyrings/ubuntu-archive-keyring.gpg
RUN apk add --no-cache gpgv xz && mkdir /data && chown 65532 /data
COPY --from=build /cache /cache
USER 65532
ENTRYPOINT ["/cache"]

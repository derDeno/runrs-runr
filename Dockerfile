FROM --platform=$BUILDPLATFORM node:24-alpine AS webui
WORKDIR /ui
COPY internal/webui/package*.json ./
RUN npm ci
COPY internal/webui/ ./
RUN npm run build

FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=webui /ui/dist ./internal/webui/dist
ARG RUNRS_RUNR_VERSION=devel
ARG RUNRS_RUNR_AGENT_VERSION=devel
ARG RUNRS_RUNR_RELEASE_TAG
ARG RUNRS_RUNR_REVISION
RUN pkg=github.com/derDeno/runrs-runr/internal/buildinfo && \
    CGO_ENABLED=0 go build -trimpath \
    -ldflags "-X $pkg.Version=$RUNRS_RUNR_VERSION -X $pkg.Revision=$RUNRS_RUNR_REVISION -X $pkg.ReleaseTag=$RUNRS_RUNR_RELEASE_TAG" \
    -o /out/ ./cmd/runrs-runr-controller ./cmd/hostctl ./cmd/statectl && \
    CGO_ENABLED=0 go build -trimpath \
    -ldflags "-X $pkg.Version=$RUNRS_RUNR_AGENT_VERSION -X $pkg.Revision=$RUNRS_RUNR_REVISION" \
    -o /out/agent ./cmd/agent

FROM alpine:3.23
ARG RUNRS_RUNR_VERSION=devel
ARG RUNRS_RUNR_REVISION
LABEL org.opencontainers.image.version=$RUNRS_RUNR_VERSION org.opencontainers.image.revision=$RUNRS_RUNR_REVISION
RUN adduser -D -u 10001 runner && install -d -o runner -g runner -m 0700 /state
COPY --from=build /out/ /usr/local/bin/
USER runner
EXPOSE 8080 8081 8443
ENTRYPOINT ["runrs-runr-controller"]
CMD ["-listen=0.0.0.0:8080", "-data=/state"]

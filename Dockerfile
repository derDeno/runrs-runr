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
ARG RUNRS_RUNR_REVISION
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-X github.com/derDeno/runrs-runr/internal/buildinfo.Version=$RUNRS_RUNR_VERSION -X github.com/derDeno/runrs-runr/internal/buildinfo.Revision=$RUNRS_RUNR_REVISION" \
    -o /out/ ./cmd/runrs-runr-controller ./cmd/agent ./cmd/hostctl ./cmd/statectl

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

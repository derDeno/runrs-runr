FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/runrs-runr-controller ./cmd/agent ./cmd/hostctl ./cmd/statectl

FROM alpine:3.23
RUN adduser -D -u 10001 runner && install -d -o runner -g runner -m 0700 /state
COPY --from=build /out/ /usr/local/bin/
USER runner
EXPOSE 8080 8081 8443
ENTRYPOINT ["runrs-runr-controller"]
CMD ["-listen=0.0.0.0:8080", "-data=/state"]

ARG GOLANG_VERSION=1

FROM golang:${GOLANG_VERSION} AS build

WORKDIR /app

COPY go.mod go.mod
COPY go.sum go.sum
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" main.go
RUN go test -v ./...
RUN PERF_RUNS=1 PERF_REMOTE_LATENCY_MS=1 go test -v -tags perf -run '^(TestPerf|TestPerfStampede)$' ./test/perf/
RUN go vet ./...

FROM scratch

COPY --from=build /app/main /main
COPY --from=build /etc/ssl/certs /etc/ssl/certs

# Run as a non-root user.
USER 1000:1000

ENTRYPOINT ["/main"]

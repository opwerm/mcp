# Everything goes through here; CI runs the same recipes.

check: fmt vet lint test chart

fmt:
    @test -z "$(gofmt -l .)" || (gofmt -l . && echo "FAIL: run gofmt -w ." && exit 1)

vet:
    go vet ./...

lint:
    golangci-lint run ./...

# With the race detector, against real servers in throw-away containers
# (Docker), or the ones named by TEST_DATABASE_URL and TEST_S3_ENDPOINT.
test *args="./...":
    CGO_ENABLED=1 hack/with-services.sh go test -race -timeout 10m {{args}}

# The library chart: lint it, and test it through the fixture chart in
# charts/testdata (part of `go test`; needs helm).
chart:
    helm lint charts/mcp-lib
    go test ./charts/...

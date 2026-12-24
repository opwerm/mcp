# Everything goes through here; CI runs the same recipes.

check: fmt vet lint test chart

fmt:
    @test -z "$(gofmt -l .)" || (gofmt -l . && echo "FAIL: run gofmt -w ." && exit 1)

vet:
    go vet ./...

lint:
    golangci-lint run ./...

# With the race detector in CI. The tests of the library chart (charts/) need
# helm.
test:
    {{ if env("CI", "") != "" { "CGO_ENABLED=1 go test -race -timeout 8m ./..." } else { "go test -timeout 8m ./..." } }}

# The library chart: lint it, and test it through the fixture charts in
# charts/testdata, also without the test cache (a template is not Go).
chart:
    helm lint charts/mcp-lib
    go test -count=1 ./charts/

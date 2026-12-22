#!/bin/sh
# gofmt.sh ARGS… — run gofmt from the Go toolchain go.mod declares, not
# whatever Go is installed (#283). gofmt output may change between releases,
# so `make fmt-check` (ci-go) and a developer's `make fmt` must use the same
# one. In CI that is the installed toolchain (setup-go reads go.mod); on a
# machine with another Go, `go` fetches it once into the module cache.
set -eu
cd "$(dirname "$0")/../.."
version=$(sed -n 's/^go //p' go.mod)
goroot=$(GOTOOLCHAIN="go$version" go env GOROOT)
exec "$goroot/bin/gofmt" "$@"

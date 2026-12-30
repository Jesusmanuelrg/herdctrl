#!/bin/bash
# Every change must pass this. It needs Go and govulncheck, and uses staticcheck when it is installed.
set -euo pipefail
cd "$(dirname "$0")/.."
PATH="$PATH:$(go env GOPATH)/bin"
test -z "$(gofmt -l .)" || { gofmt -l .; echo "gofmt: the files above need formatting"; exit 1; }
for os in darwin linux windows; do GOOS=$os go vet ./...; done
go test -race -count=1 ./...
for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go build -trimpath -o /dev/null ./cmd/herdctrl
done
if command -v staticcheck >/dev/null; then for os in darwin linux windows; do GOOS=$os staticcheck ./...; done; fi
command -v govulncheck >/dev/null || { echo "govulncheck is missing: go install golang.org/x/vuln/cmd/govulncheck@latest"; exit 1; }
govulncheck ./...
echo "check: all passed"

#!/bin/sh
# Build spellweb and run the local checks (POSIX sh, works in Git Bash/WSL).
#
# Usage:
#   ./scripts/build.sh            # vet, test, and build ./dist/spellweb
#   ./scripts/build.sh --skip-tests
#
# Environment:
#   GOOS, GOARCH   target platform (default: host)
#   VERSION        value for main.version (default: dev)
#   OUT            output path (default: dist/spellweb, or .exe on windows)
#
# Release metadata: the binary is built with CGO_ENABLED=0; the SQLite driver
# (modernc.org/sqlite) is pure Go, so the result is a static binary.

set -eu

skip_tests=0
for arg in "$@"; do
  case "$arg" in
    --skip-tests) skip_tests=1 ;;
    -h|--help)
      sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "unknown argument: $arg" >&2
      exit 2
      ;;
  esac
done

goos="${GOOS:-$(go env GOOS)}"
goarch="${GOARCH:-$(go env GOARCH)}"
version="${VERSION:-dev}"
out="${OUT:-}"
if [ -z "$out" ]; then
  out="dist/spellweb"
  if [ "$goos" = "windows" ]; then
    out="${out}.exe"
  fi
fi

echo "== go build ./... =="
go build ./...

echo "== go vet ./... =="
go vet ./...

if [ "$skip_tests" -eq 0 ]; then
  echo "== go test ./... =="
  go test ./...
fi

if [ ! -d cmd/spellweb ]; then
  echo "SKIP binary: cmd/spellweb is not present in this checkout" >&2
  exit 0
fi

echo "== build ${goos}/${goarch} -> ${out} =="
mkdir -p "$(dirname "$out")"
CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
  go build -trimpath -buildvcs=false \
    -ldflags="-s -w -X main.version=${version}" \
    -o "$out" ./cmd/spellweb
echo "wrote ${out}"

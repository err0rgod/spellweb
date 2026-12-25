# syntax=docker/dockerfile:1.7
#
# spellweb container image.
#
# Stage "spell":   download the pinned spell CLI release for the target
#                  architecture and verify it against SHA256SUMS.txt.
# Stage "build":   compile spellweb with CGO disabled (the SQLite driver is
#                  pure Go), cross-compiling for TARGETOS/TARGETARCH on the
#                  build platform.
# Stage "runtime": minimal Alpine image with a non-root user, the spell
#                  binary, and /data as the only persistent writable location.
#
# Build:
#   docker build -t spellweb .
#   docker build --build-arg SPELL_VERSION=v1.0.2 -t spellweb .
#
# No secrets are baked into the image. Configure spellweb at runtime through
# environment variables (see .env.example and docs/deploy.md).

ARG SPELL_VERSION=v1.0.2

# ---------------------------------------------------------------------------
# spell CLI release binary (verified against the release SHA256SUMS.txt)
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM alpine:3.21 AS spell

ARG SPELL_VERSION
ARG TARGETARCH

RUN set -eu; \
    case "${TARGETARCH}" in \
      amd64|arm64) ;; \
      *) echo "ERROR: unsupported TARGETARCH '${TARGETARCH}'; spell releases provide linux_amd64 and linux_arm64 assets only" >&2; exit 1 ;; \
    esac; \
    apk add --no-cache ca-certificates curl; \
    asset="spell_${SPELL_VERSION}_linux_${TARGETARCH}.tar.gz"; \
    base="https://github.com/spell-cli/spell/releases/download/${SPELL_VERSION}"; \
    work="$(mktemp -d)"; \
    echo "Fetching ${base}/${asset}"; \
    if ! curl -fsSL --retry 3 --retry-delay 2 --connect-timeout 15 --max-time 180 -o "$work/$asset" "$base/$asset"; then \
      echo "ERROR: failed to download spell ${SPELL_VERSION} asset ${asset} from ${base}" >&2; \
      echo "ERROR: check SPELL_VERSION and that the release publishes a linux_${TARGETARCH} archive" >&2; \
      exit 1; \
    fi; \
    if ! curl -fsSL --retry 3 --retry-delay 2 --connect-timeout 15 --max-time 60 -o "$work/SHA256SUMS.txt" "$base/SHA256SUMS.txt"; then \
      echo "ERROR: failed to download ${base}/SHA256SUMS.txt; refusing to install an unverified spell binary" >&2; \
      exit 1; \
    fi; \
    expected="$(awk -v name="$asset" '$2 == name { print $1; exit }' "$work/SHA256SUMS.txt")"; \
    if [ -z "$expected" ]; then \
      echo "ERROR: ${asset} is not listed in the ${SPELL_VERSION} SHA256SUMS.txt" >&2; \
      exit 1; \
    fi; \
    printf '%s  %s\n' "$expected" "$work/$asset" | sha256sum -c -; \
    tar -xzf "$work/$asset" -C "$work"; \
    if [ ! -f "$work/spell" ]; then \
      echo "ERROR: ${asset} did not contain a spell binary" >&2; \
      exit 1; \
    fi; \
    mkdir -p /out; \
    cp "$work/spell" /out/spell; \
    chmod 0755 /out/spell; \
    rm -rf "$work"

# ---------------------------------------------------------------------------
# spellweb server binary
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build

ARG TARGETOS
ARG TARGETARCH

WORKDIR /src

# Dependencies first so source edits reuse the cached module download layer.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN set -eu; \
    target_os="${TARGETOS:-linux}"; \
    target_arch="${TARGETARCH:-$(go env GOARCH)}"; \
    echo "Building spellweb for ${target_os}/${target_arch}"; \
    mkdir -p /out; \
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" \
      go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/spellweb ./cmd/spellweb

# ---------------------------------------------------------------------------
# Runtime
# ---------------------------------------------------------------------------
FROM alpine:3.21 AS runtime

ARG SPELL_VERSION

LABEL org.opencontainers.image.title="spellweb" \
      org.opencontainers.image.description="Hosted companion server for the spell CLI" \
      org.opencontainers.image.source="https://github.com/spell-cli/spellweb" \
      org.opencontainers.image.url="https://github.com/spell-cli/spellweb" \
      dev.spell.cli.version="${SPELL_VERSION}"

# ca-certificates: HTTPS calls to the LLM provider and to GitHub for packs.
# tzdata: accurate timestamps in audit rows when TZ is configured.
# busybox already provides wget, which the HEALTHCHECK uses.
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 spell \
 && adduser -S -D -H -u 10001 -G spell -h /home/spell -s /sbin/nologin spell \
 && mkdir -p /home/spell /data/packs /data/cache /data/config \
 && chown -R spell:spell /home/spell /data

COPY --from=spell /out/spell /usr/local/bin/spell
COPY --from=build /out/spellweb /usr/local/bin/spellweb

# HOME is set as required by the spell CLI. Its cache and config locations are
# redirected to the /data volume so the image runs with a read-only root
# filesystem: spell extracts embedded bootstrap packs into the user cache
# directory and the server installs tool packs into SPELL_PACKS_DIR.
ENV HOME=/home/spell \
    XDG_CACHE_HOME=/data/cache \
    XDG_CONFIG_HOME=/data/config \
    SPELLWEB_ADDR=0.0.0.0:8080 \
    SPELLWEB_DATA_DIR=/data \
    SPELL_PACKS_DIR=/data/packs \
    SPELLWEB_SPELL_BIN=/usr/local/bin/spell

WORKDIR /data
USER spell
EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/usr/local/bin/spellweb"]

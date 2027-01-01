# syntax=docker/dockerfile:1

# The builder tag must stay equal to the toolchain go.mod asks for — its
# `toolchain` directive where there is one, otherwise the `go` line, which is
# the order actions/setup-go reads them in. Every CI Go job resolves its
# toolchain with `go-version-file: go.mod`, so a builder ahead of that directive
# ships a binary compiled by a toolchain no unit, race or e2e run ever
# exercised — GOTOOLCHAIN only ever upgrades, never downgrades, so the newer
# image simply wins. A release candidate reached this line that way. CI
# now asserts the equality (`Builder toolchain matches go.mod` in
# .github/workflows/ci.yml), and Dependabot is told to leave pre-release tags of
# this image alone.
FROM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY web ./web

# Release identity for the asset cache-bust token (?v=<token>). The build
# context carries no .git, so without this the binary cannot learn its own
# revision and falls back to a per-start timestamp token; CI passes the commit
# sha. Empty default keeps plain `docker build .` working unchanged.
ARG BUILD_REVISION=""

ENV CGO_ENABLED=0 GOOS=linux
RUN go build -trimpath -ldflags="-s -w -X main.buildVersion=${BUILD_REVISION}" -o /out/ovumcy ./cmd/ovumcy

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS runtime-assets
WORKDIR /app

# The two packages are pinned to the revision the v3.25 main repository carried
# when this line was last bumped, so a rebuild of one commit installs the same
# files. Alpine keeps only the CURRENT revision of a package in a branch, so a
# pin goes stale as soon as the branch publishes a newer one and the build then
# fails with "no such package" until the pin is bumped: read the new revisions
# from the v3.25 main APKINDEX (the `V:` line under `P:tzdata` and
# `P:ca-certificates`) or from `apk policy` inside the pinned alpine image, and
# bump both together with the base image digest above.
#
# The runtime stage is `scratch`, so it gets a package database of its own:
# the stanzas of exactly these two packages, cut from the installed database,
# plus the base image's os-release, so an SBOM generator or an image scanner
# reports both with their versions and matches advisories against them. The
# packages the runtime does not carry stay out of it, so nothing is reported
# that is not in the image.
RUN apk add --no-cache tzdata=2026f-r0 ca-certificates=20261020-r0 \
    && addgroup -S -g 10001 ovumcy \
    && adduser -S -D -H -u 10001 -G ovumcy -h /app ovumcy \
    && mkdir -p /app/data /app/fence /out/apk \
    && awk 'BEGIN { RS = ""; ORS = "\n\n" } /(^|\n)P:(tzdata|ca-certificates)\n/' /lib/apk/db/installed > /out/apk/installed \
    && [ "$(grep -c '^P:' /out/apk/installed)" -eq 2 ]

FROM scratch AS runtime
WORKDIR /app

COPY --from=runtime-assets /etc/passwd /etc/group /etc/
COPY --from=runtime-assets /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=runtime-assets /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=runtime-assets /out/apk/installed /lib/apk/db/installed
COPY --from=runtime-assets /etc/os-release /etc/os-release
COPY --from=runtime-assets --chown=10001:10001 --chmod=0700 /app/data /app/data
# /app/fence is the mountpoint for the calendar-feed restore fence. It is a
# SECOND persistent location on purpose: the fence proves the database in
# front of the app is the one this instance last wrote, so it only works
# while it stays out of every database backup. The directory exists in the
# image, owned by the app user, so a named volume mounted on it inherits that
# owner (a volume on a path the image lacks is created root-owned and cannot
# be written). Left unmounted it sits on the container's writable layer —
# or, under --read-only, on a layer that cannot be written — and
# CALENDAR_FEED_FENCE_REQUIRE_MOUNT below makes the app refuse to start
# either way, writing nothing, unless CALENDAR_FEED_FENCE_OPTOUT=true: a
# fence on the writable layer is lost on every recreation of the container,
# and the next start would read the database as a restored backup.
COPY --from=runtime-assets --chown=10001:10001 --chmod=0700 /app/fence /app/fence
COPY --from=builder --chown=0:0 --chmod=0755 /out/ovumcy /app/ovumcy
# The release archives carry the same three files (release-binaries.yml).
COPY --chown=0:0 --chmod=0644 LICENSE THIRD_PARTY_LICENSES.md THIRD_PARTY_LICENSE_TEXTS.txt /usr/share/licenses/ovumcy/

USER 10001:10001

EXPOSE 8080
ENV DB_PATH=/app/data/ovumcy.db
ENV CALENDAR_FEED_FENCE_PATH=/app/fence/calendar-feed.fence
ENV CALENDAR_FEED_FENCE_REQUIRE_MOUNT=true
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD ["/app/ovumcy", "healthcheck"]
CMD ["/app/ovumcy"]

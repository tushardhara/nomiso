# syntax=docker/dockerfile:1
#
# The nomisod image (docs/DEPLOY.md). Litestream is the entrypoint and runs
# nomisod as its child, so nothing is written to the database unreplicated
# (docs/BACKUP.md, "Litestream runs nomisod").
#
# Built on the Mac from the repo root, never on the shared server:
#
#   docker buildx build --platform linux/amd64 -f deploy/nomisod/Dockerfile \
#     --build-arg VERSION=$(git rev-parse --short HEAD) -t nomisod:<rev> --load .
#
# The build context is the whole repo, but Dockerfile.dockerignore next to
# this file lets in only go.mod, go.sum, cmd/, internal/ and the Litestream
# config, so nothing private can reach the image.

# Go: the 1.26 line that go.mod names, at its latest patch release
# (https://go.dev/dl/?mode=json lists go1.26.12, checked 10 Dec 2026).
# The build stage runs on the Mac's own platform and cross-compiles: nomisod
# is pure Go (modernc.org/sqlite), so CGO_ENABLED=0 needs no C toolchain.
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine3.24@sha256:f473c015711368d851c672cbbffac9492ca04923772cac4ca142e41a1c18f183 AS build
ARG TARGETOS TARGETARCH
ARG VERSION=0.0.0-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/tushardhara/nomiso/internal/version.Version=${VERSION}" \
      -o /out/nomisod ./cmd/nomisod

# Litestream v0.5.20, the version docs/BACKUP.md tested, from its official
# GitHub release (https://github.com/benbjohnson/litestream/releases/tag/v0.5.20,
# published 8 Dec 2026). The SHA-256 values are the release's checksums.txt
# entries for the two tarballs; they also match GitHub's asset digests and a
# local download, all checked 10 Dec 2026. A mismatch fails the build.
FROM --platform=$BUILDPLATFORM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS litestream
ARG TARGETARCH
ARG LITESTREAM_VERSION=0.5.20
ARG LITESTREAM_SHA256_AMD64=4e1688865b0b3e064de9ca3c6b4145389c4835b05c416e584f034b9c3bf424f6
ARG LITESTREAM_SHA256_ARM64=3d6161620c67fbaa040e17a3cc829216199ecb6b0e0773d77ea93b0c75230328
WORKDIR /dl
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) arch=x86_64; sum=$LITESTREAM_SHA256_AMD64 ;; \
      arm64) arch=arm64;  sum=$LITESTREAM_SHA256_ARM64 ;; \
      *) echo "no Litestream checksum for $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    file=litestream-$LITESTREAM_VERSION-linux-$arch.tar.gz; \
    wget -q -O "$file" "https://github.com/benbjohnson/litestream/releases/download/v$LITESTREAM_VERSION/$file"; \
    echo "$sum  $file" | sha256sum -c -; \
    tar -xzf "$file" litestream; \
    install -m 0555 litestream /out-litestream

# Runtime. Alpine rather than a scratch image: the healthcheck uses busybox
# wget, and the restore check in docs/BACKUP.md needs the sqlite3 shell.
#   - ca-certificates-bundle: nomisod and Litestream call out over TLS
#     (Resend, the Claude API, R2, client metadata documents). It is in the
#     Alpine base already; naming it keeps it there.
#   - sqlite: for `PRAGMA integrity_check` and the FTS5 check after a restore.
#   - time/tzdata is compiled into nomisod (cmd/nomisod/main.go), so no
#     tzdata package is needed for Asia/Kolkata.
FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
# /etc/nomiso is made here: a COPY --chmod would give the directory it
# creates the file's mode too, and 0444 leaves it unsearchable.
RUN apk add --no-cache ca-certificates-bundle sqlite \
 && install -d -m 0755 /etc/nomiso \
 && install -d -o 10101 -g 10101 -m 0700 /var/lib/nomiso
COPY --from=build /out/nomisod /usr/local/bin/nomisod
COPY --from=litestream /out-litestream /usr/local/bin/litestream
COPY --chmod=0444 deploy/litestream/litestream.yml /etc/nomiso/litestream.yml
# The database path, for Litestream (litestream.yml reads ${NOMISO_DB}),
# nomisod and `nomisod admin` alike. /var/lib/nomiso is the data volume.
ENV NOMISO_DB=/var/lib/nomiso/nomiso.db
WORKDIR /var/lib/nomiso
# A fixed UID that no other container, user or file on the host uses. The M0
# stub has 10100; step 0 of docs/DEPLOY.md checks that 10101 is free.
USER 10101:10101
EXPOSE 8080
# start-period covers a first start that restores from R2 before nomisod
# listens. Probes during it that fail do not count.
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s --start-interval=5s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
# Litestream restores the database if the file is missing (and the bucket
# holds a backup), then starts nomisod and replicates until it exits. A stop
# signal goes to Litestream, which passes it on, waits for nomisod and syncs
# once more (docs/BACKUP.md). Other Litestream commands run with
# `docker compose run --rm nomisod <command> ...`.
ENTRYPOINT ["/usr/local/bin/litestream"]
CMD ["replicate", "-config", "/etc/nomiso/litestream.yml", "-restore-if-db-not-exists", "-exec", "nomisod -listen :8080"]

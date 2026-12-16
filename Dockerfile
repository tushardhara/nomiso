# The standalone nomisod image: compose.yaml next to this file, released as
# ghcr.io/tushardhara/nomiso (docs/quickstart.md). It starts nomisod directly;
# backups are up to the operator (docs/quickstart.md, "Upgrade").
# The live install's image, with Litestream, is deploy/nomisod/Dockerfile.
#
#   docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=1.2.3 .
#
# .dockerignore lets in only go.mod, go.sum, cmd/, internal/, the licence
# files and the script that collects the modules' licences.

# Go: the 1.26 line that go.mod names, at its latest patch release
# (https://go.dev/dl/?mode=json lists go1.26.12, checked 15 Dec 2026). The
# digest is the multi-platform index (docker buildx imagetools inspect).
# The build stage runs on the builder's platform and cross-compiles: nomisod
# is pure Go (modernc.org/sqlite), so CGO_ENABLED=0 needs no C toolchain.
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine3.25@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS build
ARG TARGETOS TARGETARCH
ARG VERSION=0.0.0-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY LICENSE NOTICE ./
COPY scripts/third-party-licenses.sh ./scripts/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/tushardhara/nomiso/internal/version.Version=${VERSION}" \
      -o /out/nomisod ./cmd/nomisod \
 && mkdir -p /out/data /out/doc \
 && cp LICENSE NOTICE /out/doc/ \
 && GOOS=$TARGETOS GOARCH=$TARGETARCH sh scripts/third-party-licenses.sh > /out/doc/THIRD_PARTY_LICENSES

# Runtime: Alpine 3.25.0, pinned by its index digest (checked 15 Dec 2026).
# Alpine rather than distroless: busybox wget runs the HEALTHCHECK and sh/cat
# read the development mailbox, with no extra code in nomisod. The base
# already has the CA bundle (HTTPS to Resend and the Claude API); time zones
# come from time/tzdata, compiled into nomisod (cmd/nomisod/main.go).
# No RUN here, so a cross-platform build needs no emulation.
FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
COPY --from=build /out/nomisod /usr/local/bin/nomisod
# Apache-2.0 asks for LICENSE and NOTICE with every copy; the Go modules'
# licences ask for their notices with binary copies.
COPY --from=build /out/doc /usr/share/doc/nomiso
# A named volume starts as a copy of this directory, owner and mode included,
# so the non-root user can write to it.
COPY --from=build --chown=10101:10101 --chmod=0700 /out/data /data
# nomisod and `nomisod admin` both read the database path from here.
ENV NOMISO_DB=/data/nomiso.db
WORKDIR /data
USER 10101:10101
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --start-interval=2s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
# The entrypoint takes no flags, so `nomisod admin ...` works as a command:
# `docker compose run --rm nomisod admin person list`.
ENTRYPOINT ["/usr/local/bin/nomisod"]
CMD ["-listen", ":8080"]

#!/bin/sh
# Builds the release archives into dist/: nomiso and nomisod for Linux and
# macOS on amd64 and arm64, as dist/nomiso_<version>_<os>_<arch>.tar.gz,
# with the unpacked directories beside them (the SBOM scans those).
# VERSION is the release without the v: 1.2.3 for tag v1.2.3.
# Used by .github/workflows/release.yml; runs anywhere with Go.
set -eu
version=${1:?usage: scripts/release-build.sh VERSION}
cd "$(dirname "$0")/.."
rm -rf dist
mkdir dist
for os in linux darwin; do
	for arch in amd64 arm64; do
		name=nomiso_${version}_${os}_${arch}
		for cmd in nomiso nomisod; do
			CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
				-ldflags "-s -w -X github.com/tushardhara/nomiso/internal/version.Version=$version" \
				-o "dist/$name/$cmd" "./cmd/$cmd"
		done
		cp README.md LICENSE NOTICE "dist/$name/"
		# The modules linked differ by platform.
		GOOS=$os GOARCH=$arch scripts/third-party-licenses.sh > "dist/$name/THIRD_PARTY_LICENSES"
		tar -czf "dist/$name.tar.gz" -C dist "$name"
	done
done
ls -l dist/*.tar.gz

#!/bin/sh
# Prints the licence files of Go and of every Go module linked into nomiso
# and nomisod. Release archives and the released image carry the output as
# THIRD_PARTY_LICENSES: the BSD and MIT licences of these modules ask that
# their notices go with binary copies. Fails if a module has no licence file.
# Needs the modules downloaded (go mod download). Go's own LICENSE is read
# from GOROOT, as official Go downloads and images have it; GO_LICENSE names
# another copy for toolchains packaged without it.
set -eu
cd "$(dirname "$0")/.."
mods=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}}={{.Dir}}{{end}}{{end}}' ./cmd/nomiso ./cmd/nomisod | sort -u)
golicense=${GO_LICENSE:-$(go env GOROOT)/LICENSE}
if [ ! -f "$golicense" ]; then
	echo "third-party-licenses: no Go LICENSE at $golicense; set GO_LICENSE" >&2
	exit 1
fi
printf '==== Go standard library %s: LICENSE ====\n\n' "$(go env GOVERSION)"
cat "$golicense"
for m in $mods; do
	mod=${m%%=*} dir=${m#*=} found=
	for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
		[ -f "$f" ] || continue
		printf '\n==== %s: %s ====\n\n' "$mod" "${f##*/}"
		cat "$f"
		found=1
	done
	if [ -z "$found" ]; then
		echo "third-party-licenses: no licence file for $mod in $dir" >&2
		exit 1
	fi
done

#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 || ! $1 =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
    echo "usage: scripts/package.sh vMAJOR.MINOR.PATCH [darwin|linux]" >&2
    exit 1
fi
version=$1
case ${2-} in
    '') platforms=(darwin linux) ;;
    darwin|linux) platforms=("$2") ;;
    *) echo "unsupported platform: $2" >&2; exit 1 ;;
esac

cd "$(dirname "$0")/.."
mkdir -p dist
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
host=$(go env GOHOSTOS)-$(go env GOHOSTARCH)

for os in "${platforms[@]}"; do
    for arch in amd64 arm64; do
        target=$os-$arch
        archive=dragoon-$version-$target.tar.gz
        echo "Building $archive"
        CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
            -ldflags="-s -w -X main.version=$version" -o "$stage/dragoon" ./cmd/dragoon
        COPYFILE_DISABLE=1 tar -czf "dist/$archive" -C "$stage" dragoon
        (
            cd dist
            shasum -a 256 "$archive" > "$archive.sha256"
            shasum -a 256 -c "$archive.sha256"
        )

        # Exercise the extracted binary using a disposable directory history.
        if [[ $target == "$host" ]]; then
            mkdir "$stage/install"
            tar -xzf "dist/$archive" -C "$stage/install"
            bin=$stage/install/dragoon
            [[ $("$bin" --version) == "dragoon $version" ]]
            export DRAGOON_DATA_DIR="$stage/history" DRAGOON_EXCLUDE_DIRS="" DRAGOON_RESOLVE_SYMLINKS=0
            "$bin" add -- "$stage/install"
            [[ $("$bin" query install) == "$stage/install" ]]
        fi
    done
done

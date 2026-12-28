#!/usr/bin/env bash
set -euo pipefail

version=${1:?Usage: bash packaging/build-release.sh vX.Y.Z OUTPUT_DIRECTORY}
output=${2:?Usage: bash packaging/build-release.sh vX.Y.Z OUTPUT_DIRECTORY}
if [[ ! $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    printf 'Expected a stable tag of the form vX.Y.Z.\n' >&2
    exit 1
fi

mkdir -p "$output"
output=$(cd "$output" && pwd)
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT

cp packaging/myud.service "$stage/myud.service"
cp packaging/myud-update.service "$stage/myud-update.service"
cp packaging/myud-update.timer "$stage/myud-update.timer"
for architecture in amd64 arm64 armv6; do
    bundle="myud-linux-${architecture}.tar.gz"
    go_architecture=$architecture
    [[ $architecture != armv6 ]] || go_architecture=arm
    CGO_ENABLED=0 GOOS=linux GOARCH="$go_architecture" GOAMD64=v1 GOARM64=v8.0 GOARM=6 \
        go build -trimpath -ldflags "-s -w -X github.com/MyUD-ru/agent/internal/buildinfo.Version=$version" \
        -o "$stage/myud" ./cmd/myud
    tar -C "$stage" -czf "$output/$bundle" myud myud.service myud-update.service myud-update.timer
    (cd "$output" && sha256sum -- "$bundle" > "$bundle.sha256")
done

for architecture in amd64 arm64; do
    bundle="myud-windows-${architecture}.zip"
    CGO_ENABLED=0 GOOS=windows GOARCH="$architecture" GOAMD64=v1 GOARM64=v8.0 \
        go build -trimpath -ldflags "-s -w -X github.com/MyUD-ru/agent/internal/buildinfo.Version=$version" \
        -o "$stage/myud.exe" ./cmd/myud
    CGO_ENABLED=0 GOOS=windows GOARCH="$architecture" GOAMD64=v1 GOARM64=v8.0 \
        go build -trimpath -ldflags "-s -w -H windowsgui -X github.com/MyUD-ru/agent/internal/buildinfo.Version=$version" \
        -o "$stage/myud-tray.exe" ./cmd/myud-tray
    (cd "$stage" && python3 -m zipfile -c "$output/$bundle" myud.exe myud-tray.exe)
    (cd "$output" && sha256sum -- "$bundle" > "$bundle.sha256")
done

#!/usr/bin/env bash
set -euo pipefail

version="${1:-}"
output="${2:-}"
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ || -z "$output" ]]; then
    echo "usage: $0 vMAJOR.MINOR.PATCH[-PRERELEASE] output-directory" >&2
    exit 2
fi
if [[ -e skill-library || -e skill-changer.toml ]]; then
    echo "Run this script from the public source checkout." >&2
    exit 2
fi

mkdir -p "$output"
output=$(cd "$output" && pwd)
staging=$(mktemp -d)
trap 'rm -rf -- "$staging"' EXIT
assets=()

payload="$staging/payload"
mkdir -p "$payload/examples" "$payload/docs"
cp LICENSE NOTICE THIRD_PARTY_NOTICES README.md README.ja.md SECURITY.md "$payload/"
cp -R examples/quickstart "$payload/examples/"
cp -R docs/media "$payload/docs/"
cp -R skills "$payload/"

for os in darwin linux windows; do
    for arch in amd64 arm64; do
        name="skill-changer-${version}-${os}-${arch}"
        package="$staging/$name"
        mv -- "$payload" "$package"
        executable=skill-changer
        if [[ "$os" == windows ]]; then
            executable=skill-changer.exe
        fi
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="-s -w -X main.buildVersion=${version}" -o "$package/$executable" ./cmd/skill-changer
        if [[ "$os" == windows ]]; then
            archive="$name.zip"
            (cd "$staging" && zip -q -r "$archive" "$name")
        else
            archive="$name.tar.gz"
            tar -czf "$staging/$archive" -C "$staging" "$name"
        fi
        assets+=("$archive")
        # Keep only the shared files for the next platform.
        rm -- "$package/$executable"
        mv -- "$package" "$payload"
    done
done

cp docs/media/skill-changer-demo.mp4 "$staging/"
assets+=(skill-changer-demo.mp4)
(
    cd "$staging"
    shasum -a 256 "${assets[@]}" > SHA256SUMS
    mv -- "${assets[@]}" SHA256SUMS "$output/"
)

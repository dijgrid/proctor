#!/bin/sh
# Builds the downloads for a release into dist/: scripts/release.sh v0.1.0
# It publishes nothing. It prints the command that does.
set -eu
cd "$(dirname "$0")/.."

version=${1:-}
case $version in
v[0-9]*.[0-9]*.[0-9]*) ;;
*)
	echo "Usage: scripts/release.sh v0.1.0" >&2
	exit 2
	;;
esac
if [ -n "$(git status --porcelain)" ]; then
	echo "Commit your changes first, so that the release matches a commit." >&2
	exit 1
fi

rm -rf dist
mkdir dist
for target in darwin-arm64 darwin-amd64 linux-arm64 linux-amd64 windows-arm64 windows-amd64; do
	os=${target%-*} arch=${target#*-} ext=
	[ "$os" != windows ] || ext=.exe
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
		-ldflags "-s -w -X github.com/dijgrid/proctor/internal/app.Version=$version" \
		-o "dist/proctor-$target$ext" ./cmd/proctor
done
cd dist
if command -v sha256sum >/dev/null 2>&1; then
	sha256sum proctor-* >SHA256SUMS
else
	shasum -a 256 proctor-* >SHA256SUMS
fi
ls -l

echo
echo "To publish, once this commit is on GitHub:"
echo "  gh release create $version dist/* --repo dijgrid/proctor --target $(git rev-parse HEAD) --title $version --generate-notes"

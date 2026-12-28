#!/bin/sh
# Builds what people get, and looks whether it is right and below the limits of the plan.
# The checks and the releases both use this, so a release is built as what was tested:
#
#	sh check/build.sh windows         the app, workmate-update, workmate-release and workmate-admin, on Windows
#	sh check/build.sh linux           the first three and the server, on Linux
#	sh check/build.sh image           the image of the server, with Docker
#	sh check/build.sh packages MORE   on Ubuntu: what the app for Linux needs, and MORE
#
# What it builds goes in bin, or in the folder OUT. With RELEASE=2026.12.28 the app and the
# server know that they are that release. Without it they are own builds.
set -eu
cd "$(dirname "$0")/.."
out=${OUT:-bin}
release=${RELEASE:-}
if [ -n "$release" ]; then
  go run ./internal/release/make name "$release" # else it would count as an own build
fi
name=${release:+ -X github.com/leonx03/workmate/internal/server.Release=$release}

below() { # FILE LIMIT
  size=$(wc -c < "$1")
  echo "$1: $((size)) bytes, and the limit is $2"
  [ "$size" -lt "$2" ] || { echo "$1 is too large" >&2; exit 1; }
}

right_app() { # FILE, and workmate-release
  below "$1" 40000000
  [ "$(go version -m "$1" | sed -n 's/.*-tags=//p' | tr -d '\r')" = "$(tr -d '\r' < cmd/workmate/tags)" ] ||
    { echo "$1 is not built with the list in cmd/workmate/tags" >&2; exit 1; }
  go run ./internal/release/make holds "$release" "$1"
  # The app has the same package in it, but nothing with which the owner releases. That it
  # is in the other program shows that this looks for the right name.
  inside='internal/release.(*Owner).Run'
  grep -aqF "$inside" "$2" || { echo "$2 has no $inside" >&2; exit 1; }
  ! grep -aqF "$inside" "$1" || { echo "$1 has $inside in it, which is for the owner only" >&2; exit 1; }
}

right_server() { # FILE
  below "$1" 30000000
  go run ./internal/release/make holds "$release" "$1"
}

# In the app the page is packed: go takes that file in the place of web/index.html. Any
# other build has the page as it is, and works the same.
pack_page() {
  page=$(mktemp -d) # not in bin, as all in there is handed on
  trap 'rm -r "$page"' EXIT
  page=$(cygpath -m "$page" 2>/dev/null || echo "$page") # go on Windows does not know /tmp
  gzip -9 -n -c web/index.html > "$page/index.html.gz"
  echo "{\"Replace\": {\"web/index.html\": \"$page/index.html.gz\"}}" > "$page/overlay.json"
  WORKMATE_TEST_PAGE=packed go test -count=1 -tags "$(cat cmd/workmate/tags)" -overlay "$page/overlay.json" ./web
}

case ${1:-} in
windows)
  mkdir -p "$out"
  pack_page
  go generate ./cmd/workmate
  CGO_ENABLED=0 go build -overlay "$page/overlay.json" -trimpath -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w -H windowsgui$name" -o "$out/workmate.exe" ./cmd/workmate
  go run ./internal/packed/make "$out/workmate.exe"
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-update.exe" ./cmd/workmate-update
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-release.exe" ./cmd/workmate-release
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H windowsgui" -o "$out/workmate-admin.exe" ./cmd/workmate-admin
  right_app "$out/workmate.exe" "$out/workmate-release.exe"
  below "$out/workmate-admin.exe" 8000000
  ;;
linux)
  mkdir -p "$out"
  pack_page
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w$name" -o "$out/workmate-server" ./cmd/workmate-server
  CGO_ENABLED=0 GOARCH=arm64 go build -trimpath -ldflags="-s -w$name" -o "$out/workmate-server-arm64" ./cmd/workmate-server
  go build -overlay "$page/overlay.json" -trimpath -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w$name" -o "$out/workmate" ./cmd/workmate
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-update" ./cmd/workmate-update
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-release" ./cmd/workmate-release
  right_app "$out/workmate" "$out/workmate-release"
  right_server "$out/workmate-server"
  right_server "$out/workmate-server-arm64"
  ;;
image)
  mkdir -p "$out"
  image=workmate-server:${release:-own}
  docker build --platform linux/amd64 --provenance=false --sbom=false \
    --build-arg COMMIT="$(git rev-parse HEAD)" --build-arg RELEASE="$release" -t "$image" .
  docker save -o "$out/workmate-server.tar" "$image"
  # The program as it is in the image. This container never starts.
  look=$(mktemp -d)
  made=$(docker create "$image")
  docker cp "$made:/usr/bin/workmate-server" "$look/workmate-server"
  docker rm -v "$made" > /dev/null
  right_server "$look/workmate-server"
  rm -r "$look"
  ;;
packages)
  shift
  # The mirror of GitHub is sometimes so slow that this took 15 minutes. It takes
  # seconds, so after 90 the rest comes from Ubuntu itself.
  fetch="apt-get update -qq && apt-get install -y -qq --download-only libgtk-4-dev libwebkitgtk-6.0-dev $*"
  sudo timeout -k 5 90 sh -c "$fetch" || {
    echo "::warning::The mirror is slow or fails, so another one is used"
    grep -rl azure.archive.ubuntu.com /etc/apt | xargs -r sudo sed -i 's/azure\.archive\.ubuntu\.com/archive.ubuntu.com/g'
    sudo sh -c "$fetch"
  }
  sudo apt-get install -y -qq libgtk-4-dev libwebkitgtk-6.0-dev "$@"
  ;;
*)
  sed -n '2,/^set /s/^# \{0,1\}//p' "$0"
  exit 2
  ;;
esac

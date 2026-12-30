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

# For the size of the app only, see "Size" in the plan. Our own code gets no copies of small
# functions in the place where they are called. Not in sift, which reads a text letter by
# letter and would take 1.7 times as long: for each package the last one that names it counts.
# And functions begin at a multiple of 16 bytes, not 32.
our=github.com/leonx03/workmate/internal
no_copies="-gcflags=$our/...=-l -gcflags=$our/sift="
closer=-funcalign=16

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

# Wails looks up the methods of each service that an app hands it. This app hands it none,
# but one such lookup makes the linker keep every exported method of every type, which is
# 7 MB. So go sees Wails here as the folder wails, which is only in the overlay: the files of
# the module as they are, but for one line. With that a service would be an error at the
# start. Not on Linux, where the library for D-Bus has such a lookup too.
drop_methods() {
  go mod download github.com/wailsapp/wails/v3 # it may not be here yet, and this holds it to go.sum
  from=$(go list -m -f '{{.Dir}}' github.com/wailsapp/wails/v3 | tr '\\' /)
  file=pkg/application/bindings.go
  lookup='getMethods(service.Instance())'
  [ "$(grep -cF "$lookup" "$from/$file")" = 1 ] ||
    { echo "$file of Wails does not have $lookup once, so look again how to leave it out" >&2; exit 1; }
  sed "s/$lookup/[]*BoundMethod(nil), fmt.Errorf(\"this app is built without services, see check\/build.sh\")/" "$from/$file" > "$page/bindings.go"
  {
    sed 's/}}$/,/' "$page/overlay.json"
    (cd "$from" && find go.mod go.sum internal pkg -type f ! -path "$file") | sed "s|.*|\"wails/&\": \"$from/&\",|"
    echo "\"wails/$file\": \"$page/bindings.go\"}}"
  } > "$page/all.json"
  mv "$page/all.json" "$page/overlay.json"
  cp go.sum "$page/go.sum"
  { cat go.mod; echo; echo 'replace github.com/wailsapp/wails/v3 => ./wails'; } > "$page/go.mod"
}

case ${1:-} in
windows)
  mkdir -p "$out"
  # The helper first: the app names the one that belongs to it, and takes no other.
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H windowsgui" -o "$out/workmate-admin.exe" ./cmd/workmate-admin
  sum=$(sha256sum < "$out/workmate-admin.exe" | cut -c1-64)
  [ ${#sum} -eq 64 ] || { echo "$out/workmate-admin.exe has no hash" >&2; exit 1; }
  mark=workmate-admin-sha256:$sum
  name="$name -X $our/admin.Mark=$mark"
  pack_page
  drop_methods
  go generate ./cmd/workmate
  CGO_ENABLED=0 go build -modfile "$page/go.mod" -overlay "$page/overlay.json" -trimpath $no_copies -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w $closer -H windowsgui$name" -o "$out/workmate.exe" ./cmd/workmate
  go run ./internal/packed/make "$out/workmate.exe"
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-update.exe" ./cmd/workmate-update
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-release.exe" ./cmd/workmate-release
  right_app "$out/workmate.exe" "$out/workmate-release.exe"
  below "$out/workmate-admin.exe" 8000000
  grep -aqF "$mark" "$out/workmate.exe" || { echo "$out/workmate.exe does not name its workmate-admin.exe" >&2; exit 1; }
  ! grep -aqF 'reflect.Value.Method' "$out/workmate.exe" ||
    { echo "$out/workmate.exe looks up methods by reflection, which costs 7 MB: see drop_methods" >&2; exit 1; }
  ;;
linux)
  mkdir -p "$out"
  pack_page
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w$name" -o "$out/workmate-server" ./cmd/workmate-server
  CGO_ENABLED=0 GOARCH=arm64 go build -trimpath -ldflags="-s -w$name" -o "$out/workmate-server-arm64" ./cmd/workmate-server
  go build -overlay "$page/overlay.json" -trimpath $no_copies -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w $closer$name" -o "$out/workmate" ./cmd/workmate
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

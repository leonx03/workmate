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
#
# For a test of the update only, and never for people:
#
#	OUT=FOLDER sh check/build.sh windows trial http://127.0.0.1:PORT/... NAME:KEY,...
#
# builds the app and what belongs to it, with that address and those public keys in the place
# of the real ones, and looks at nothing. The same with linux.
set -eu
cd "$(dirname "$0")/.."
out=${OUT:-bin}
release=${RELEASE:-}
if [ -n "$release" ]; then
  go run ./internal/release/make name "$release" # else it would count as an own build
fi
name=${release:+ -X github.com/leonx03/workmate/internal/server.Release=$release}
trial=
if [ "${2:-}" = trial ]; then
  case ${3:-} in
  http://127.0.0.1:*) ;;
  *) echo "a trial looks for releases on this computer only" >&2; exit 2 ;;
  esac
  [ -n "${OUT:-}" ] && [ -n "${4:-}" ] || { echo "a trial needs a folder OUT and keys" >&2; exit 2; }
  # Its own project in Docker too, so that it never meets the server of a person.
  trial=" -X github.com/leonx03/workmate/internal/release.address=$3 -X github.com/leonx03/workmate/internal/release.keys=$4 -X github.com/leonx03/workmate/internal/replace.Project=workmate-install"
  name="$name$trial"
fi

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

right_app() { # FILE, workmate-update, and workmate-release
  below "$1" 40000000
  [ "$(go version -m "$1" | sed -n 's/.*-tags=//p' | tr -d '\r')" = "$(tr -d '\r' < cmd/workmate/tags)" ] ||
    { echo "$1 is not built with the list in cmd/workmate/tags" >&2; exit 1; }
  go run ./internal/release/make holds "$release" "$1"
  # It looks at GitHub and nowhere else, and both trust the keys of the source and no other.
  go run ./internal/release/make fixed "$1" "$2"
  # The app has the same package in it, but nothing with which the owner releases. That it
  # is in the other program shows that this looks for the right name.
  inside='internal/release.(*Owner).Run'
  grep -aqF "$inside" "$3" || { echo "$3 has no $inside" >&2; exit 1; }
  ! grep -aqF "$inside" "$1" || { echo "$1 has $inside in it, which is for the owner only" >&2; exit 1; }
}

right_server() { # FILE
  below "$1" 30000000
  line=$(awk 'length > 80 { print; exit }' web/index.html)
  ! grep -aqF -e "$line" "$1" || { echo "$1 has the page as it is, and not packed" >&2; exit 1; }
  go run ./internal/release/make holds "$release" "$1"
}

# In the app and the server the page is packed: go takes that file in the place of
# web/index.html. The Dockerfile does the same for the image. Any other build has the page
# as it is, and works the same. page.json is that alone: what drop_methods adds to
# overlay.json is for the app only.
pack_page() {
  page=$(mktemp -d) # not in bin, as all in there is handed on
  trap 'rm -rf "$page" wails' EXIT # wails: see drop_methods
  page=$(cygpath -m "$page" 2>/dev/null || echo "$page") # go on Windows does not know /tmp
  gzip -9 -n -c web/index.html > "$page/index.html.gz"
  echo "{\"Replace\": {\"web/index.html\": \"$page/index.html.gz\"}}" > "$page/page.json"
  cp "$page/page.json" "$page/overlay.json"
  WORKMATE_TEST_PAGE=packed go test -count=1 -tags "$(cat cmd/workmate/tags)" -overlay "$page/overlay.json" ./web
}

# One lookup of methods by reflection makes the linker keep every exported method of every
# type, which is megabytes. Two libraries have one, and this app needs neither:
#
#   - Wails looks up the methods of each service that an app hands it. This app hands it
#     none. With one there would be an error at the start.
#   - On Linux, the library for D-Bus looks up the methods of what other programs may call:
#     the icon in the tray, and the first app when a second one starts. Here these get their
#     methods by name, with a function that the library has for that. For anything else it
#     gives an error. TestWhatOthersCall in check looks whether all are there.
#
# So go sees both libraries as folders that are only in the overlay: the files of the module
# as they are, but for those lines. This stops if a line is not there once any more, or if
# Wails hands something new to D-Bus: then look again how to leave the lookup out.
drop_methods() { # SYSTEM
  cp go.sum "$page/go.sum"
  cp go.mod "$page/go.mod"
  sed 's/}}$/,/' "$page/overlay.json" > "$page/files"
  table='conn.ExportMethodTable(map[string]any'
  as_folder wails github.com/wailsapp/wails/v3 go.mod go.sum internal pkg
  change pkg/application/bindings.go 'getMethods(service.Instance())' \
    '[]*BoundMethod(nil), fmt.Errorf("this app is built without services, see check/build.sh")'
  if [ "$1" = linux ]; then
    change pkg/application/single_instance_linux.go 'conn.Export(f, ' "$table{\"SendMessage\": f.SendMessage}, "
    for node in node menuNode; do
      new="introspect.NewIntrospectable(&$node)"
      change pkg/application/systemtray_linux.go "conn.Export($new, " "$table{\"Introspect\": $new.Introspect}, "
    done
    # Those three. With nil something is only taken away.
    [ "$(grep -rhF 'conn.Export(' --include='*.go' --exclude='*_test.go' "$from/pkg" "$from/internal" | grep -cvF 'conn.Export(nil, ')" = 3 ] ||
      { echo "Wails hands something else to D-Bus than drop_methods knows" >&2; exit 1; }
    # Files with C in them are built in their own folder, so that one has to be there. And go
    # reads some files next to them past the overlay, such as a header with the system in its
    # name. So all that is not Go is really there. Git ignores this folder, or the app would
    # count as built with changes, and it goes away at the end.
    grep -rl --include='*.go' '^import "C"' "$from/pkg" "$from/internal" | sed "s|^$from/||; s|/[^/]*$||" | sort -u > "$page/with_c"
    while read -r c; do
      mkdir -p "wails/$c"
      find "$from/$c" -maxdepth 1 -type f ! -name '*.go' -exec cp {} "wails/$c/" \;
    done < "$page/with_c"

    as_folder godbus github.com/godbus/dbus/v5 .
    change prop/prop.go 'conn.Export(p, ' "$table{\"Get\": p.Get, \"GetAll\": p.GetAll, \"Set\": p.Set}, "
    change export.go 'return conn.export(getMethods(v, mapping), path, iface, false)' \
      'if v != nil { return fmt.Errorf("dbus: this app is built without a lookup of the methods of %T, see check/build.sh", v) }; return conn.export(nil, path, iface, false)'
  fi
  sed '$ s/,$/}}/' "$page/files" > "$page/overlay.json"
}

as_folder() { # FOLDER MODULE WHAT...
  folder=$1
  go mod download "$2" # it may not be here yet, and this holds it to go.sum
  from=$(go list -m -f '{{.Dir}}' "$2" | tr '\\' /)
  printf '\nreplace %s => ./%s\n' "$2" "$folder" >> "$page/go.mod"
  shift 2
  (cd "$from" && find "$@" -type f) | sed "s|^\./||; s|.*|\"$folder/&\": \"$from/&\",|" >> "$page/files"
}

change() { # FILE TEXT NEW, in the module of the last as_folder
  copy=$page/$folder/$1
  if [ ! -e "$copy" ]; then
    mkdir -p "${copy%/*}"
    cat "$from/$1" > "$copy" # not cp, as nobody may write in the files of a module
    sed "s|\"$from/$1\"|\"$copy\"|" "$page/files" > "$page/changed"
    mv "$page/changed" "$page/files"
  fi
  [ "$(grep -cF "$2" "$copy")" = 1 ] ||
    { echo "$1 of $folder does not have $2 once, so look again how to leave it out" >&2; exit 1; }
  TEXT=$2 NEW=$3 awk '
    at = index($0, ENVIRON["TEXT"]) { $0 = substr($0, 1, at - 1) ENVIRON["NEW"] substr($0, at + length(ENVIRON["TEXT"])) }
    { print }' "$copy" > "$page/changed"
  mv "$page/changed" "$copy"
}

# The names of all functions are in the app, for a stack trace. This one is only there if
# something can call it.
no_lookup() { # FILE
  ! grep -aqF 'reflect.Value.Method' "$1" ||
    { echo "$1 looks up methods by reflection, which costs megabytes: see drop_methods" >&2; exit 1; }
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
  drop_methods windows
  go generate ./cmd/workmate
  CGO_ENABLED=0 go build -modfile "$page/go.mod" -overlay "$page/overlay.json" -trimpath $no_copies -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w $closer -H windowsgui$name" -o "$out/workmate.exe" ./cmd/workmate
  go run ./internal/packed/make "$out/workmate.exe"
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w$trial" -o "$out/workmate-update.exe" ./cmd/workmate-update
  [ -z "$trial" ] || exit 0
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-release.exe" ./cmd/workmate-release
  right_app "$out/workmate.exe" "$out/workmate-update.exe" "$out/workmate-release.exe"
  below "$out/workmate-admin.exe" 8000000
  grep -aqF "$mark" "$out/workmate.exe" || { echo "$out/workmate.exe does not name its workmate-admin.exe" >&2; exit 1; }
  no_lookup "$out/workmate.exe"
  ;;
linux)
  mkdir -p "$out"
  pack_page
  drop_methods linux
  if [ -z "$trial" ]; then
    CGO_ENABLED=0 go build -overlay "$page/page.json" -trimpath -ldflags="-s -w$name" -o "$out/workmate-server" ./cmd/workmate-server
    CGO_ENABLED=0 GOARCH=arm64 go build -overlay "$page/page.json" -trimpath -ldflags="-s -w$name" -o "$out/workmate-server-arm64" ./cmd/workmate-server
  fi
  go build -modfile "$page/go.mod" -overlay "$page/overlay.json" -trimpath $no_copies -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w $closer$name" -o "$out/workmate" ./cmd/workmate
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w$trial" -o "$out/workmate-update" ./cmd/workmate-update
  [ -z "$trial" ] || exit 0
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$out/workmate-release" ./cmd/workmate-release
  right_app "$out/workmate" "$out/workmate-update" "$out/workmate-release"
  no_lookup "$out/workmate"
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

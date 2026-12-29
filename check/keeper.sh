#!/bin/sh
# Builds the keeper of keys, and looks whether it is below its own limit. It is a program
# apart from the app, so it does not count for the limit of the app. The checks and the
# releases both use this:
#
#	sh check/keeper.sh SYSTEM...      for windows, linux or both
#
# What it builds goes in bin, or in the folder OUT. Most of its size is the library of
# 1Password, which is one closed part and cannot be made smaller here.
set -eu
cd "$(dirname "$0")/.."
out=${OUT:-bin}
limit=27000000
[ $# -gt 0 ] || { sed -n '2,/^set /s/^# \{0,1\}//p' "$0"; exit 2; }
mkdir -p "$out"
for system; do
  case $system in
  windows) file=$out/workmate-keeper.exe ;;
  linux) file=$out/workmate-keeper ;;
  *) echo "$system is not a system to build for" >&2; exit 2 ;;
  esac
  CGO_ENABLED=0 GOOS=$system GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$file" ./cmd/workmate-keeper
  size=$(wc -c < "$file")
  echo "$file: $((size)) bytes, and the limit is $limit"
  [ "$size" -lt "$limit" ] || { echo "$file is too large" >&2; exit 1; }
  # What TestKeyChange adds to one of its own, see check/keeper. That it finds this name there
  # shows that this is the right one to look for.
  ! grep -aqF vault.example "$file" || { echo "$file has the made-up vault of the checks in it" >&2; exit 1; }
done

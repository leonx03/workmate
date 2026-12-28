#!/bin/sh
# Runs all parts: first those that do not depend on each other beside each other, then the measuring alone.
# sh run.sh [cycles for each of the four stress runs]
export GOFLAGS="-p=2 -mod=mod" GOPROXY=off GOMEMLIMIT=1500MiB
b=$(mktemp -d) || exit 1
go build -o "$b/trial.exe" ./trial && "$b/trial.exe" -build -bin "$b" || exit 1
for i in 1 2 3 4; do "$b/trial.exe" -bin "$b" -only stress -cycles "${1:-75}" >"$b/stress$i.txt" 2>&1 & done
for s in long question,half ends fit,door; do "$b/trial.exe" -bin "$b" -only $s >"$b/$s.txt" 2>&1 & done
wait
"$b/trial.exe" -bin "$b" -only cost >"$b/zcost.txt" 2>&1
cat "$b"/*.txt
rm -r "$b"

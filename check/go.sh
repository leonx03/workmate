#!/bin/sh
# Runs Go in a container, on a copy of this repository, for a computer without
# Go or a C compiler:
#
#	sh check/go.sh 'go vet ./... && go test ./...'
#
# The two caches are Docker volumes on disk, shared by all runs. All else is in
# the container and goes away with it, also when a run fails or is stopped.
# Nothing goes to /tmp of the computer: on many Linux systems that is memory.
# Without DAC_OVERRIDE, root obeys the rights of files, as the tests expect.
set -eu
cd "$(dirname "$0")/.."
exec docker run --rm --init --label workmate-go --cap-drop DAC_OVERRIDE -v "$PWD:/src:ro" \
  -v workmate-gocache:/root/.cache -v workmate-gomod:/go/pkg/mod \
  golang:1.27-alpine sh -euc '
    apk add -q --no-cache git bash
    mkdir /work && cd /src && tar -cf - --exclude=./.git --exclude=./.workmate --exclude=./look . | tar -xof - -C /work
    cd /work && eval "$1"' sh "${1:-go test ./internal/...}"

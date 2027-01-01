# The server only: one file on an empty image, without a shell.
# By its hash, because this makes a file of a release: a tag can get another image. For a
# newer Go: docker buildx imagetools inspect golang:1.27-alpine
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# The page goes in packed, as in check/build.sh.
RUN gzip -9 -n -c web/index.html > /page.gz && echo '{"Replace": {"web/index.html": "/page.gz"}}' > /page.json
# The repository is not in here, so the server only knows its version if it is told.
# RELEASE is only for check/build.sh, which looks whether that name is right.
ARG TARGETOS TARGETARCH COMMIT= RELEASE=
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -overlay /page.json -trimpath -ldflags="-s -w -X github.com/leonx03/workmate/internal/server.Commit=$COMMIT -X github.com/leonx03/workmate/internal/server.Release=$RELEASE" -o /out/workmate-server ./cmd/workmate-server
RUN mkdir -m 700 /out/data

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/workmate-server /usr/bin/workmate-server
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
ENV PATH=/usr/bin WORKMATE_DIR=/data
VOLUME /data
ENTRYPOINT ["/usr/bin/workmate-server"]

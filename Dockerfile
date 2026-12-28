# The server only: one file on an empty image, without a shell.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# The repository is not in here, so the server only knows its version if it is told.
# RELEASE is only for check/build.sh, which looks whether that name is right.
ARG TARGETOS TARGETARCH COMMIT= RELEASE=
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X github.com/leonx03/workmate/internal/server.Commit=$COMMIT -X github.com/leonx03/workmate/internal/server.Release=$RELEASE" -o /out/workmate-server ./cmd/workmate-server
RUN mkdir -m 700 /out/data

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/workmate-server /usr/bin/workmate-server
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
ENV PATH=/usr/bin WORKMATE_DIR=/data
VOLUME /data
ENTRYPOINT ["/usr/bin/workmate-server"]

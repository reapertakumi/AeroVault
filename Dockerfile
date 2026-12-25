# syntax=docker/dockerfile:1
# Cross-compiles on the build machine's native arch (no QEMU), outputs a tiny static image.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION=dev
ARG RELEASE=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION} -X main.release=${RELEASE}" -o /out/aerovault ./cmd/aerovault \
 && mkdir -p /out/data /out/backups

# A small ffmpeg (about 15 MB) that converts, trims and captions videos.
FROM --platform=$BUILDPLATFORM ubuntu:24.04 AS ffmpeg
ARG TARGETARCH
COPY scripts/build-ffmpeg.sh /build-ffmpeg.sh
RUN sh /build-ffmpeg.sh $TARGETARCH /out/ffmpeg

FROM scratch
COPY --from=build /out/aerovault /aerovault
COPY --from=ffmpeg /out/ffmpeg /ffmpeg
COPY --from=build --chown=1000:1000 /out/data /data
COPY --from=build --chown=1000:1000 /out/backups /backups
USER 1000:1000
ENV AV_DATA_DIR=/data AV_BACKUP_DIR=/backups AV_ADDR=:8080 AV_HTTPS_ADDR=:9999
EXPOSE 8080 9999 2022
VOLUME ["/data", "/backups"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/aerovault", "healthcheck"]
ENTRYPOINT ["/aerovault"]
CMD ["serve"]

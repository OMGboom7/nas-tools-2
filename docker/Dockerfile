ARG NASTOOL_DISTRO=alpine

FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend-builder
WORKDIR /build/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS backend-builder
WORKDIR /build/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
COPY VERSION ./
ARG TARGETOS
ARG TARGETARCH
RUN GOOS="$TARGETOS" GOARCH="$TARGETARCH" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.releaseVersion=v$(cat VERSION)" -o /out/nas-tools-go ./cmd/server
RUN mkdir -p /out/licenses \
    && cp "$(go list -m -f '{{.Dir}}' github.com/longbridgeapp/opencc)/LICENSE" /out/licenses/opencc-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/liuzl/da)/LICENSE" /out/licenses/da-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/liuzl/cedar-go)/LICENSE.md" /out/licenses/cedar-go-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/minio/minio-go/v7)/LICENSE" /out/licenses/minio-go-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/minio/minio-go/v7)/NOTICE" /out/licenses/minio-go-NOTICE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/chromedp/chromedp)/LICENSE" /out/licenses/chromedp-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/chromedp/cdproto)/LICENSE" /out/licenses/cdproto-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/chromedp/sysutil)/LICENSE" /out/licenses/chromedp-sysutil-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/go-json-experiment/json)/LICENSE" /out/licenses/go-json-experiment-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/gobwas/ws)/LICENSE" /out/licenses/gobwas-ws-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/gobwas/httphead)/LICENSE" /out/licenses/gobwas-httphead-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/shirou/gopsutil/v4)/LICENSE" /out/licenses/gopsutil-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/tklauser/go-sysconf)/LICENSE" /out/licenses/go-sysconf-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/tklauser/numcpus)/LICENSE" /out/licenses/numcpus-LICENSE \
    && cp "$(go list -m -f '{{.Dir}}' github.com/gobwas/pool)/LICENSE" /out/licenses/gobwas-pool-LICENSE

FROM alpine:3.24 AS ct2-alpine
RUN apk add --no-cache build-base cmake ninja git ffmpeg-dev linux-headers
FROM debian:trixie-slim AS ct2-debian
RUN apt-get update && apt-get install -y --no-install-recommends \
        build-essential ca-certificates cmake git libavutil-dev ninja-build \
    && rm -rf /var/lib/apt/lists/*

FROM ct2-debian AS whisper-debian
WORKDIR /build
RUN git init whisper \
    && git -C whisper remote add origin https://github.com/ggml-org/whisper.cpp.git \
    && git -C whisper fetch --depth=1 origin 4979e04f5dcaccb36057e059bbaed8a2f5288315 \
    && git -C whisper checkout --detach FETCH_HEAD \
    && cmake -S whisper -B out -G Ninja -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
        -DWHISPER_BUILD_TESTS=OFF -DGGML_NATIVE=OFF \
        -DGGML_AVX=OFF -DGGML_AVX2=OFF -DGGML_FMA=OFF -DGGML_F16C=OFF -DGGML_BMI2=OFF \
    && cmake --build out --target whisper-cli --parallel 2 \
    && strip out/bin/whisper-cli

FROM ct2-${NASTOOL_DISTRO} AS ct2-builder
WORKDIR /build
RUN git init ct2 \
    && git -C ct2 remote add origin https://github.com/OpenNMT/CTranslate2.git \
    && git -C ct2 fetch --depth=1 origin 91d46ec8e21f49ba19f65e79872e0c87c51f4027 \
    && git -C ct2 checkout --detach FETCH_HEAD \
    && git -C ct2 submodule update --init --depth=1 third_party/ruy third_party/spdlog third_party/cpu_features \
    && git -C ct2/third_party/ruy submodule update --init --depth=1 third_party/cpuinfo
COPY backend/native/ct2-whisper/ helper/
# The pinned spdlog uses fstat64, which musl exposes through this feature macro.
RUN cmake -S helper -B out -G Ninja -DCT2_SOURCE=/build/ct2 \
       -DCMAKE_CXX_FLAGS=-D_LARGEFILE64_SOURCE \
       -DCMAKE_BUILD_TYPE=Release -DCMAKE_POLICY_VERSION_MINIMUM=3.5 \
       -DBUILD_CLI=OFF -DBUILD_TESTS=OFF -DBUILD_SHARED_LIBS=OFF \
       -DWITH_MKL=OFF -DWITH_RUY=ON -DRUY_MINIMAL_BUILD=ON -DOPENMP_RUNTIME=COMP \
    && cmake --build out --target nastool-ct2-whisper --parallel 2 \
    && strip out/nastool-ct2-whisper \
    && mkdir -p /out/licenses \
    && cp ct2/LICENSE /out/licenses/CTranslate2-LICENSE \
    && cp ct2/third_party/ruy/LICENSE /out/licenses/ruy-LICENSE \
    && cp ct2/third_party/ruy/third_party/cpuinfo/LICENSE /out/licenses/cpuinfo-LICENSE \
    && cp ct2/third_party/spdlog/LICENSE /out/licenses/spdlog-LICENSE \
    && cp ct2/third_party/cpu_features/LICENSE /out/licenses/cpu_features-LICENSE

FROM alpine:3.24 AS runtime-alpine
RUN apk add --no-cache ca-certificates tzdata libgomp libstdc++ ffmpeg whisper.cpp rclone aria2 chromium su-exec \
    && addgroup -S -g 911 nt && adduser -S -u 911 -G nt -h /app nt

FROM debian:trixie-slim AS runtime-debian
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates tzdata libgomp1 ffmpeg rclone aria2 chromium chromium-sandbox util-linux \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 911 nt && useradd --uid 911 --gid nt --home-dir /app --create-home nt
COPY --from=whisper-debian /build/out/bin/whisper-cli /usr/local/bin/whisper-cli
COPY --from=whisper-debian /build/whisper/LICENSE /usr/share/licenses/nas-tools-go/whisper.cpp-LICENSE

FROM runtime-${NASTOOL_DISTRO}
RUN command -v whisper-cli && command -v chromium && test -u /usr/lib/chromium/chrome-sandbox \
    && ! command -v python && ! command -v python3 && ! command -v pip && ! command -v pip3 \
    && mkdir -p /config && chown 911:911 /config
WORKDIR /app
COPY --from=frontend-builder /build/frontend/dist /app/frontend/dist
COPY --from=ct2-builder /build/out/nastool-ct2-whisper /usr/local/bin/nastool-ct2-whisper
COPY --from=ct2-builder /out/licenses /usr/share/licenses/nas-tools-go
COPY --from=backend-builder /out/nas-tools-go /usr/local/bin/nas-tools-go
COPY --from=backend-builder /out/licenses /usr/share/licenses/nas-tools-go
COPY web/backend/user.sites.bin /app/user.sites.bin
COPY config/default-category.yaml /app/default-category.yaml
COPY scripts/sqls/ /app/scripts/sqls/
COPY --chmod=755 docker/entrypoint.sh /usr/local/bin/nas-tools-entrypoint
ENV HOME="/app" \
    NASTOOL_INIT_SQL_DIR="/app/scripts/sqls" \
    NASTOOL_DISABLE_LEGACY="true" \
    NASTOOL_CONFIG="/config/config.yaml" \
    NASTOOL_FRONTEND_DIST="/app/frontend/dist" \
    NASTOOL_SITE_CATALOG="/app/user.sites.bin" \
    NASTOOL_DEFAULT_CATEGORY="/app/default-category.yaml" \
    NASTOOL_BROWSER_BINARY="/usr/bin/chromium" \
    TZ="Asia/Shanghai"
EXPOSE 3000
VOLUME ["/config"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 CMD ["env", "NASTOOL_DISABLE_LEGACY=true", "/usr/local/bin/nas-tools-go", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/nas-tools-entrypoint"]

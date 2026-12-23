# Headless mkvauto: web UI on :8080, MakeMKV + HandBrakeCLI included.
# Build: docker build -t mkvauto .

# grav1synth (AV1 grain tables) is built against this image's ffmpeg and
# embedded in mkvauto (internal/tools).
FROM rust:1.91-slim-trixie AS grav1synth
RUN apt-get update && apt-get install -y --no-install-recommends \
        git clang pkg-config libavformat-dev libavcodec-dev libavutil-dev \
        libswresample-dev libswscale-dev libavfilter-dev libavdevice-dev \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY scripts/build-grav1synth.sh scripts/grav1synth-grain-flag.patch scripts/
RUN mkdir -p internal/tools/bin && bash scripts/build-grav1synth.sh

FROM golang:1.25-trixie AS app
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=grav1synth /src/internal/tools/bin/grav1synth internal/tools/bin/
# cgo: PP-OCR (subtitle OCR) runs on ONNX Runtime, loaded at runtime.
RUN CGO_ENABLED=1 go build -tags headless -trimpath -ldflags="-s -w" -o /out/mkvauto .

# MakeMKV is not packaged by Debian: build makemkvcon from the official tarballs.
FROM debian:trixie-slim AS makemkv
ARG MAKEMKV_VERSION=2.0.0
RUN apt-get update && apt-get install -y --no-install-recommends \
        build-essential pkg-config curl ca-certificates \
        libssl-dev libexpat1-dev zlib1g-dev libavcodec-dev \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /build
RUN for p in oss bin; do \
        curl -fsSL "https://www.makemkv.com/download/makemkv-$p-$MAKEMKV_VERSION.tar.gz" | tar xz; \
    done
RUN cd makemkv-oss-$MAKEMKV_VERSION \
    && ./configure --prefix=/usr --disable-gui \
    && make -j"$(nproc)" \
    && make install DESTDIR=/out
RUN cd makemkv-bin-$MAKEMKV_VERSION \
    && mkdir -p tmp && echo accepted > tmp/eula_accepted \
    && make install PREFIX=/usr DESTDIR=/out

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
        handbrake-cli ffmpeg eject ca-certificates libssl3t64 libexpat1 zlib1g libavcodec61 \
        tesseract-ocr tesseract-ocr-eng \
        gddrescue 7zip \
    && rm -rf /var/lib/apt/lists/*
COPY --from=makemkv /out/usr/ /usr/
COPY --from=app /out/mkvauto /usr/local/bin/mkvauto
# The page is read from disk at runtime; mount a folder here to change it
# without rebuilding.
COPY frontend /usr/share/mkvauto/web
RUN ldconfig

# Config, queue, logs and the MakeMKV license all live under $HOME.
ENV HOME=/config \
    MKVAUTO_LISTEN=:8080 \
    MKVAUTO_ENCODED_DIR=/media
VOLUME /config
EXPOSE 8080 8081
ENTRYPOINT ["mkvauto"]

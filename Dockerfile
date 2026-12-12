FROM debian:bookworm-slim AS native
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl unzip \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /build
RUN mkdir download unpack \
    && case "$TARGETARCH" in \
       amd64) arch=x86_64; sha=817bf6e070d96117ed3d9e96f61be1f922e699104ed9ab47a59e3b22dc1d2d6a ;; \
       arm64) arch=arm64; sha=7ef80b08045c0c2f1d114b745b8bb50306ef34f27bf7682894c4d5aad7625c81 ;; \
       *) exit 1 ;; esac \
    && curl --fail --location --proto '=https' --tlsv1.2 \
       "https://github.com/pytgcalls/ntgcalls/releases/download/v3.0.7/ntgcalls.linux-${arch}-shared_libs.zip" \
       -o download/ntgcalls.zip \
    && printf '%s  %s\n' "$sha" download/ntgcalls.zip | sha256sum -c - \
    && unzip -q download/ntgcalls.zip -d unpack

FROM golang:1.27.5-bookworm AS build
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY --from=native /build/unpack /opt/ntgcalls
COPY cmd ./cmd
COPY internal ./internal
COPY api ./api
ENV CGO_ENABLED=1 CGO_CFLAGS="-I/opt/ntgcalls/include" CGO_LDFLAGS="-L/opt/ntgcalls/lib"
RUN go build -tags ntgcalls -trimpath -ldflags='-s -w' -o /out/tg2sip ./cmd/tg2sip

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates libstdc++6 libgcc-s1 zlib1g libasound2 libpulse0 libglib2.0-0 \
    libx11-6 libxext6 libxrandr2 libxcomposite1 libxcursor1 libxdamage1 libxfixes3 libxi6 libxtst6 \
    ffmpeg tini \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 1000 --create-home gateway \
    && mkdir -p /app/sessions /app/config /usr/share/licenses/ntgcalls \
    && chown -R gateway:gateway /app
COPY --from=native /build/unpack/lib/ /usr/local/lib/
COPY --from=native /build/unpack/LICENSE /build/unpack/THIRD_PARTY_NOTICES.md /usr/share/licenses/ntgcalls/
COPY LICENSE NOTICE /usr/share/licenses/tg2sip-go/
COPY --from=build /out/tg2sip /usr/local/bin/tg2sip
RUN ldconfig
WORKDIR /app
USER gateway
ENV CONFIG_PATH=/app/config/config.yaml SESSION_DIR=/app/sessions HTTP_LISTEN=127.0.0.1:8080
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/tg2sip"]
CMD ["serve"]

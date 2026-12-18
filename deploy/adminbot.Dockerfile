FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/adminbot ./cmd/adminbot
COPY internal/speeddial ./internal/speeddial
RUN CGO_ENABLED=0 go build -p 1 -trimpath -ldflags='-s -w' -o /adminbot ./cmd/adminbot

FROM andrius/asterisk@sha256:6ef1eb2dd14f34c4b5d226cd05a98aeda000bcaf4ac05f49c6c199a09249f8b7
WORKDIR /app
RUN mkdir -p .local/pbx/managed sessions/speeddial state && chown 1000:999 state
COPY --from=build /adminbot /usr/local/bin/adminbot
USER 1000:999
ENTRYPOINT ["/usr/local/bin/adminbot"]
CMD []

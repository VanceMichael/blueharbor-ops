FROM --platform=$BUILDPLATFORM golang:1.23-bookworm AS build

ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/blueharbor ./cmd/server

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --create-home blueharbor \
    && install -d -o blueharbor -g blueharbor /app/data
WORKDIR /app
COPY --from=build /out/blueharbor /usr/local/bin/blueharbor
USER blueharbor
EXPOSE 8080
VOLUME ["/app/data"]
ENV BLUEHARBOR_ADDR=:8080 BLUEHARBOR_DB=/app/data/blueharbor.db
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 CMD curl --fail --silent http://127.0.0.1:8080/readyz || exit 1
ENTRYPOINT ["/usr/local/bin/blueharbor"]

# syntax=docker/dockerfile:1

# Pure-Go build (modernc SQLite), cross-compiled for the target platform.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -tags moderncsqlite \
	-ldflags "-s -w \
		-X github.com/klppl/nubbe/internal/bouncer.Version=$VERSION \
		-X github.com/klppl/nubbe/config.DefaultPath=/etc/nubbe/config \
		-X github.com/klppl/nubbe/config.DefaultUnixAdminPath=/run/nubbe/admin \
		-X github.com/klppl/nubbe/config.DefaultUnixAdminAPIPath=/run/nubbe/adminapi" \
	-o /out/ ./cmd/nubbed ./cmd/nubbectl ./cmd/nubbedb
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
	-ldflags "-s -w -X main.Version=$VERSION" \
	-o /out-engine/nubbe-engine ./cmd/nubbe-engine

FROM alpine:3.24 AS engine
RUN apk add --no-cache ca-certificates tzdata \
	&& adduser -D -H -u 1000 nubbe \
	&& mkdir -p /run/nubbe-engine /var/lib/nubbe-engine \
	&& chown nubbe:nubbe /run/nubbe-engine /var/lib/nubbe-engine \
	&& chmod 0700 /var/lib/nubbe-engine
COPY --from=build /out-engine/nubbe-engine /usr/local/bin/
USER nubbe
VOLUME /run/nubbe-engine
HEALTHCHECK --interval=30s --timeout=10s --start-period=10s --retries=3 \
	CMD ["nubbe-engine", "-check"]
ENTRYPOINT ["nubbe-engine"]

FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata \
	&& adduser -D -H -u 1000 nubbe \
	&& mkdir -p /etc/nubbe /var/lib/nubbe /run/nubbe \
	&& chown nubbe:nubbe /var/lib/nubbe /run/nubbe
COPY --from=build /out/ /usr/local/bin/
COPY contrib/docker/config /etc/nubbe/config
USER nubbe
VOLUME /var/lib/nubbe
# ircs, web admin, WebSocket: only what your config actually listens on
EXPOSE 6697 8080 8081
ENTRYPOINT ["nubbed"]

FROM --platform=$BUILDPLATFORM golang:1.26.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/netscale-dashboard ./cmd/netscale-dashboard
COPY internal ./internal
COPY dashboard/web.go ./dashboard/
COPY dashboard/web ./dashboard/web
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -trimpath -ldflags="-s -w" -o /netscale-dashboard ./cmd/netscale-dashboard

FROM alpine:3.22
RUN apk add --no-cache su-exec \
    && addgroup -g 1000 netscale \
    && adduser -D -u 1000 -G netscale netscale \
    && mkdir /data && chown netscale:netscale /data
COPY --from=build /netscale-dashboard /usr/local/bin/netscale-dashboard
COPY --chmod=755 dashboard/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENV HOST=0.0.0.0 PORT=8787 DATA_FILE=/data/netscale.db
EXPOSE 8787
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["netscale-dashboard"]
